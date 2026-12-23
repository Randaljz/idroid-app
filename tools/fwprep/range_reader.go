// SPDX-License-Identifier: GPL-3.0-or-later

package main

// An io.ReaderAt over HTTP Range requests, so the AEA/APFS readers can pull
// only the segments that hold allowlisted files straight from Apple's CDN
// instead of downloading a whole IPSW member first (docs/APP-ONLY.md).
// Reads are served from a small block cache: the AEA reader touches segment
// headers scattered across the image, and one Range request per ReadAt
// would be thousands of tiny requests.

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

const (
	rangeBlockSize   = 1 << 20 // 1 MiB per fetched block
	rangeCacheBlocks = 64      // 64 MiB of cached blocks at most
)

// httpRangeReaderAt is a read-only, concurrency-safe io.ReaderAt over one
// HTTP resource that answers Range requests with 206.
type blockCall struct {
	done chan struct{}
	b    []byte
	err  error
}

type httpRangeReaderAt struct {
	url    string
	client *http.Client
	size   int64

	mu       sync.Mutex
	blocks   map[int64][]byte
	order    []int64 // block indexes, oldest first
	inflight map[int64]*blockCall
	seen     map[int64]int64 // every block ever fetched: unique-byte accounting
	maxBlocks int

	fetched atomic.Int64 // bytes actually downloaded, for accounting/tests
}

// newHTTPRangeReaderAt probes the resource with a one-byte Range request to
// learn its size and that ranges are honored. A server answering 200 (range
// ignored) is rejected: silently downloading the whole member is exactly
// what app-only mode exists to avoid.
func newHTTPRangeReaderAt(ctx context.Context, url string, client *http.Client) (*httpRangeReaderAt, error) {
	if client == nil {
		client = http.DefaultClient
	}
	maxBlocks := rangeCacheBlocks
	if v := os.Getenv("IDROID_RANGE_CACHE_BLOCKS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			maxBlocks = n
		}
	}
	r := &httpRangeReaderAt{url: url, client: client, blocks: map[int64][]byte{},
		inflight: map[int64]*blockCall{}, seen: map[int64]int64{}, maxBlocks: maxBlocks}
	_, total, err := r.fetch(ctx, 0, 0)
	if err != nil {
		return nil, err
	}
	r.size = total
	return r, nil
}

func (r *httpRangeReaderAt) Size() int64 { return r.size }

// FetchedBytes is how many body bytes have been downloaded so far.
func (r *httpRangeReaderAt) FetchedBytes() int64 { return r.fetched.Load() }

// Blocks reports fetched block index -> byte size, for the debug trace.
func (r *httpRangeReaderAt) Blocks() map[int64]int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[int64]int64, len(r.seen))
	for idx, size := range r.seen {
		out[idx] = size
	}
	return out
}

// UniqueBytes is bytes covered by distinct blocks ever fetched: the true
// selective-download size, without eviction refetches double-counted.
func (r *httpRangeReaderAt) UniqueBytes() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	var total int64
	for _, size := range r.seen {
		total += size
	}
	return total
}

// fetch downloads bytes [start, end] inclusive and returns them with the
// resource's total size from Content-Range.
func (r *httpRangeReaderAt) fetch(ctx context.Context, start, end int64) ([]byte, int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.url, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		return nil, 0, fmt.Errorf("range %d-%d of %s: %s (ranges not honored?)", start, end, r.url, resp.Status)
	}
	total, err := parseContentRange(resp.Header.Get("Content-Range"), start, end)
	if err != nil {
		return nil, 0, fmt.Errorf("%s: %w", r.url, err)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, end-start+1))
	if err != nil {
		return nil, 0, err
	}
	if int64(len(body)) != end-start+1 {
		return nil, 0, fmt.Errorf("range %d-%d of %s: got %d bytes", start, end, r.url, len(body))
	}
	r.fetched.Add(int64(len(body)))
	return body, total, nil
}

// parseContentRange checks "bytes START-END/TOTAL" against the request.
func parseContentRange(h string, wantStart, wantEnd int64) (int64, error) {
	rest, ok := strings.CutPrefix(h, "bytes ")
	if !ok {
		return 0, fmt.Errorf("bad Content-Range %q", h)
	}
	span, totalStr, ok := strings.Cut(rest, "/")
	if !ok {
		return 0, fmt.Errorf("bad Content-Range %q", h)
	}
	startStr, endStr, ok := strings.Cut(span, "-")
	if !ok {
		return 0, fmt.Errorf("bad Content-Range %q", h)
	}
	start, err1 := strconv.ParseInt(startStr, 10, 64)
	end, err2 := strconv.ParseInt(endStr, 10, 64)
	total, err3 := strconv.ParseInt(totalStr, 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || start != wantStart || end != wantEnd || total <= end {
		return 0, fmt.Errorf("Content-Range %q does not match request %d-%d", h, wantStart, wantEnd)
	}
	return total, nil
}

func (r *httpRangeReaderAt) block(ctx context.Context, idx int64) ([]byte, error) {
	r.mu.Lock()
	if b, ok := r.blocks[idx]; ok {
		r.mu.Unlock()
		return b, nil
	}
	if call, ok := r.inflight[idx]; ok { // singleflight: share one download
		r.mu.Unlock()
		<-call.done
		return call.b, call.err
	}
	call := &blockCall{done: make(chan struct{})}
	r.inflight[idx] = call
	r.mu.Unlock()

	start := idx * rangeBlockSize
	end := min(start+rangeBlockSize, r.size) - 1
	b, _, err := r.fetch(ctx, start, end)

	r.mu.Lock()
	if err == nil {
		r.seen[idx] = int64(len(b))
		r.blocks[idx] = b
		r.order = append(r.order, idx)
		for len(r.order) > r.maxBlocks {
			delete(r.blocks, r.order[0])
			r.order = r.order[1:]
		}
	}
	delete(r.inflight, idx)
	call.b, call.err = b, err
	close(call.done)
	r.mu.Unlock()
	return b, err
}

// ReadAt implements io.ReaderAt. It has no context of its own (the AEA/APFS
// readers do not pass one), so fetches use context.Background; callers that
// need cancellation wrap the http.Client transport.
func (r *httpRangeReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, fmt.Errorf("negative offset %d", off)
	}
	if off >= r.size {
		return 0, io.EOF
	}
	want := min(int64(len(p)), r.size-off)
	done := int64(0)
	for done < want {
		pos := off + done
		b, err := r.block(context.Background(), pos/rangeBlockSize)
		if err != nil {
			return int(done), err
		}
		done += int64(copy(p[done:want], b[pos%rangeBlockSize:]))
	}
	if want < int64(len(p)) {
		return int(done), io.EOF
	}
	return int(done), nil
}

// sectionReaderAt is an io.ReaderAt window [off, off+size) of another
// ReaderAt: one IPSW member inside the whole IPSW on the CDN.
type sectionReaderAt struct {
	r    io.ReaderAt
	off  int64
	size int64
}

func (s sectionReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, fmt.Errorf("negative offset %d", off)
	}
	if off >= s.size {
		return 0, io.EOF
	}
	if int64(len(p)) > s.size-off {
		n, err := s.r.ReadAt(p[:s.size-off], s.off+off)
		if err == nil {
			err = io.EOF
		}
		return n, err
	}
	return s.r.ReadAt(p, s.off+off)
}
