// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func rangeServer(t *testing.T, data []byte) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "member", time.Unix(0, 0), bytes.NewReader(data))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestHTTPRangeReaderAtSelective(t *testing.T) {
	data := make([]byte, 8<<20) // 8 MiB stand-in for an IPSW member
	for i := range data {
		data[i] = byte(i >> 12)
	}
	srv := rangeServer(t, data)

	r, err := newHTTPRangeReaderAt(context.Background(), srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Size() != int64(len(data)) {
		t.Fatalf("size %d, want %d", r.Size(), len(data))
	}

	// Two small reads far apart: only their blocks may be downloaded.
	buf := make([]byte, 4096)
	if _, err := r.ReadAt(buf, 1000); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(buf, data[1000:5096]) {
		t.Fatal("first read mismatch")
	}
	if _, err := r.ReadAt(buf, 6<<20); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(buf, data[6<<20:6<<20+4096]) {
		t.Fatal("second read mismatch")
	}
	// Probe (1 B) + two 1 MiB blocks, far below the 8 MiB whole.
	if got := r.FetchedBytes(); got > 2*(1<<20)+1 {
		t.Fatalf("fetched %d bytes, want <= %d", got, 2*(1<<20)+1)
	}

	// Cached block: no new download.
	before := r.FetchedBytes()
	if _, err := r.ReadAt(buf, 2000); err != nil {
		t.Fatal(err)
	}
	if r.FetchedBytes() != before {
		t.Fatal("cached read downloaded again")
	}

	// Tail read crossing EOF.
	n, err := r.ReadAt(buf, int64(len(data))-100)
	if n != 100 || err != io.EOF {
		t.Fatalf("tail read n=%d err=%v", n, err)
	}
	if _, err := r.ReadAt(buf, int64(len(data))); err != io.EOF {
		t.Fatalf("past-end err=%v", err)
	}
}

func TestHTTPRangeReaderAtRejectsNoRange(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("whole file, no ranges"))
	}))
	defer srv.Close()
	if _, err := newHTTPRangeReaderAt(context.Background(), srv.URL, nil); err == nil {
		t.Fatal("server ignoring Range was accepted")
	}
}

func TestHTTPRangeReaderAtConcurrent(t *testing.T) {
	data := make([]byte, 4<<20)
	for i := range data {
		data[i] = byte(i)
	}
	srv := rangeServer(t, data)
	r, err := newHTTPRangeReaderAt(context.Background(), srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			buf := make([]byte, 8192)
			off := int64(g) * 100000
			if _, err := r.ReadAt(buf, off); err != nil {
				t.Error(err)
				return
			}
			if !bytes.Equal(buf, data[off:off+8192]) {
				t.Errorf("goroutine %d mismatch", g)
			}
		}(g)
	}
	wg.Wait()
}

func TestSectionReaderAt(t *testing.T) {
	data := []byte("0123456789abcdef")
	s := sectionReaderAt{r: bytes.NewReader(data), off: 4, size: 6} // "456789"
	buf := make([]byte, 10)
	n, err := s.ReadAt(buf, 0)
	if n != 6 || err != io.EOF || string(buf[:n]) != "456789" {
		t.Fatalf("n=%d err=%v %q", n, err, buf[:n])
	}
	if _, err := s.ReadAt(buf, 6); err != io.EOF {
		t.Fatalf("past-end err=%v", err)
	}
}
