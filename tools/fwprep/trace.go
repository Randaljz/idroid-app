// SPDX-License-Identifier: GPL-3.0-or-later

package main

// Debug tracing for app-only mode (docs/TRACE-FORMAT.md, ina-trace/1):
// records which range segments were fetched, which rootfs files were
// extracted, which daemons were kept, and which frameworks those files
// belong to, then exports one JSON report the Android app can share and
// ios-native-android can read as its next-API work queue. Names, paths,
// offsets and counts only; no Apple bytes ever enter a report.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type traceSegment struct {
	Offset       int64 `json:"offset"`
	Size         int64 `json:"size"`
	FetchedBytes int64 `json:"fetched_bytes"`
}
type traceFile struct {
	Path  string `json:"path"`
	Opens int    `json:"opens"`
}
type traceDaemon struct {
	Label string `json:"label"`
	Calls int    `json:"calls"`
}
type traceFramework struct {
	Name string `json:"name"`
	Path string `json:"path"`
}
type traceSymbol struct {
	Name      string `json:"name"`
	Framework string `json:"framework,omitempty"`
	Resolved  bool   `json:"resolved"`
}
type traceMissing struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}
type traceAPICall struct {
	Name      string `json:"name"`
	Framework string `json:"framework,omitempty"`
	Calls     int    `json:"calls"`
}
type traceProtection struct {
	FairPlay       bool `json:"fairplay"`
	CryptID        int  `json:"cryptid"`
	EncryptedMachO int  `json:"encrypted_mach_o"`
}
type traceAttestation struct {
	AppAttest     bool `json:"app_attest"`
	DeviceCheck   bool `json:"device_check"`
	SecureEnclave bool `json:"secure_enclave"`
}
type traceKeychain struct {
	Used         bool     `json:"used"`
	AccessGroups []string `json:"access_groups"`
}
type tracePrivateService struct {
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	Calls int    `json:"calls"`
}
type traceReport struct {
	Format          string                `json:"format"`
	Source          string                `json:"source"`
	GeneratedAt     string                `json:"generated_at"`
	App             map[string]string     `json:"app"`
	Device          map[string]string     `json:"device"`
	Segments        []traceSegment        `json:"segments"`
	Files           []traceFile           `json:"files"`
	Daemons         []traceDaemon         `json:"daemons"`
	Frameworks      []traceFramework      `json:"frameworks"`
	Symbols         []traceSymbol         `json:"symbols"`
	APICalls        []traceAPICall        `json:"api_calls"`
	Protection      traceProtection       `json:"protection"`
	Attestation     traceAttestation      `json:"attestation"`
	Keychain        traceKeychain         `json:"keychain"`
	PrivateServices []tracePrivateService `json:"private_services"`
	Missing         []traceMissing        `json:"missing"`
	Totals          map[string]int64      `json:"totals"`
}

type tracer struct {
	mu         sync.Mutex
	segments   map[int64]int64
	files      map[string]int
	daemons    map[string]int
	frameworks map[string]string
	symbols    map[string]traceSymbol
	apiCalls   map[string]*traceAPICall
	private    map[string]*tracePrivateService
	protection traceProtection
	attest     traceAttestation
	keychain   traceKeychain
	missing    map[string]traceMissing
}

func newTracer() *tracer {
	return &tracer{
		segments: map[int64]int64{}, files: map[string]int{},
		daemons: map[string]int{}, frameworks: map[string]string{},
		symbols: map[string]traceSymbol{}, apiCalls: map[string]*traceAPICall{},
		private: map[string]*tracePrivateService{}, missing: map[string]traceMissing{},
		keychain: traceKeychain{AccessGroups: []string{}},
	}
}

func (t *tracer) segment(offset, size int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if size > t.segments[offset] {
		t.segments[offset] = size
	}
}

func (t *tracer) file(path string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.files[path]++
	if name, ok := frameworkOf(path); ok {
		t.frameworks[name] = path
	}
}

func (t *tracer) daemon(label string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.daemons[label]++
	if strings.Contains(label, ".private.") {
		t.privateLocked(label, "mach")
	}
}

func (t *tracer) symbol(name, framework string, resolved bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.symbols[name] = traceSymbol{Name: name, Framework: framework, Resolved: resolved}
	t.apiCallLocked(name, framework)
	t.classifyLocked(name)
	if !resolved {
		t.missing["symbol:"+name] = traceMissing{Kind: "symbol", Name: name}
	}
}

func (t *tracer) apiCallLocked(name, framework string) {
	c := t.apiCalls[name]
	if c == nil {
		c = &traceAPICall{Name: name, Framework: framework}
		t.apiCalls[name] = c
	}
	c.Calls++
}

func (t *tracer) privateLocked(name, kind string) {
	c := t.private[name]
	if c == nil {
		c = &tracePrivateService{Name: name, Kind: kind}
		t.private[name] = c
	}
	c.Calls++
}

// classifyLocked marks attestation/keychain/private use from public
// symbol and service names only.
func (t *tracer) classifyLocked(name string) {
	switch {
	case strings.Contains(name, "DCAppAttest"):
		t.attest.AppAttest = true
	case strings.Contains(name, "DCDevice"):
		t.attest.DeviceCheck = true
	case strings.Contains(name, "SecureEnclave") || strings.Contains(name, "kSecAttrTokenIDSecureEnclave"):
		t.attest.SecureEnclave = true
	case strings.HasPrefix(name, "_SecItem") || strings.HasPrefix(name, "SecItem") ||
		strings.HasPrefix(name, "_SecKey") || strings.HasPrefix(name, "SecKey"):
		t.keychain.Used = true
	case strings.Contains(name, ".private."):
		t.privateLocked(name, "entitlement")
	}
}

func (t *tracer) protectionInfo(cryptID, encrypted int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.protection.CryptID = cryptID
	t.protection.EncryptedMachO = encrypted
	t.protection.FairPlay = cryptID != 0 || encrypted > 0
}

// frameworkOf extracts "UIKit" from .../UIKit.framework/UIKit paths.
func frameworkOf(path string) (string, bool) {
	parts := strings.Split(path, "/")
	for _, p := range parts {
		if strings.HasSuffix(p, ".framework") {
			return strings.TrimSuffix(p, ".framework"), true
		}
	}
	return "", false
}

func (t *tracer) report(source string) traceReport {
	t.mu.Lock()
	defer t.mu.Unlock()
	r := traceReport{
		Format: "ina-trace/1", Source: source,
		GeneratedAt:     time.Now().UTC().Format(time.RFC3339),
		App:             map[string]string{"name": "", "bundle_id": "", "path": ""},
		Device:          map[string]string{"model": "iPhone19,7", "os": "27.2.1"},
		Segments:        []traceSegment{}, Files: []traceFile{},
		Daemons: []traceDaemon{}, Frameworks: []traceFramework{},
		Symbols: []traceSymbol{}, APICalls: []traceAPICall{},
		PrivateServices: []tracePrivateService{}, Missing: []traceMissing{},
		Protection: t.protection, Attestation: t.attest, Keychain: t.keychain,
	}
	var fetched int64
	for off, size := range t.segments {
		r.Segments = append(r.Segments, traceSegment{Offset: off, Size: size, FetchedBytes: size})
		fetched += size
	}
	sort.Slice(r.Segments, func(i, j int) bool { return r.Segments[i].Offset < r.Segments[j].Offset })
	for p, n := range t.files {
		r.Files = append(r.Files, traceFile{Path: p, Opens: n})
	}
	sort.Slice(r.Files, func(i, j int) bool { return r.Files[i].Path < r.Files[j].Path })
	for l, n := range t.daemons {
		r.Daemons = append(r.Daemons, traceDaemon{Label: l, Calls: n})
	}
	sort.Slice(r.Daemons, func(i, j int) bool { return r.Daemons[i].Label < r.Daemons[j].Label })
	for name, p := range t.frameworks {
		r.Frameworks = append(r.Frameworks, traceFramework{Name: name, Path: p})
	}
	sort.Slice(r.Frameworks, func(i, j int) bool { return r.Frameworks[i].Name < r.Frameworks[j].Name })
	for _, s := range t.symbols {
		r.Symbols = append(r.Symbols, s)
	}
	sort.Slice(r.Symbols, func(i, j int) bool { return r.Symbols[i].Name < r.Symbols[j].Name })
	for _, c := range t.apiCalls {
		r.APICalls = append(r.APICalls, *c)
	}
	sort.Slice(r.APICalls, func(i, j int) bool { return r.APICalls[i].Name < r.APICalls[j].Name })
	for _, c := range t.private {
		r.PrivateServices = append(r.PrivateServices, *c)
	}
	sort.Slice(r.PrivateServices, func(i, j int) bool { return r.PrivateServices[i].Name < r.PrivateServices[j].Name })
	for _, m := range t.missing {
		r.Missing = append(r.Missing, m)
	}
	sort.Slice(r.Missing, func(i, j int) bool { return r.Missing[i].Name < r.Missing[j].Name })
	r.Totals = map[string]int64{
		"fetched_bytes": fetched, "segments": int64(len(r.Segments)),
		"files": int64(len(r.Files)), "daemons": int64(len(r.Daemons)),
		"frameworks": int64(len(r.Frameworks)), "symbols": int64(len(r.Symbols)),
		"missing": int64(len(r.Missing)),
	}
	return r
}

func (t *tracer) write(path, source string) error {
	data, err := json.MarshalIndent(t.report(source), "", "  ")
	if err != nil {
		return err
	}
	if dir := filepath.Dir(path); dir != "." {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
	}
	return os.WriteFile(path, append(data, '\n'), 0600)
}
