// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestTracerReport(t *testing.T) {
	tr := newTracer()
	tr.segment(0, 1048576)
	tr.segment(1048576, 524288)
	tr.file("System/Library/Frameworks/UIKit.framework/UIKit")
	tr.file("System/Library/Frameworks/UIKit.framework/UIKit")
	tr.daemon("com.apple.backboardd")
	tr.daemon("com.apple.private.example")
	tr.symbol("_OBJC_CLASS_$_UIView", "UIKit", true)
	tr.symbol("_SecItemCopyMatching", "Security", true)
	tr.symbol("_DCAppAttestService", "DeviceCheck", false)
	tr.protectionInfo(0, 0)
	path := filepath.Join(t.TempDir(), "trace.json")
	if err := tr.write(path, "idroid-app-fwprep"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var r traceReport
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatal(err)
	}
	if r.Format != "ina-trace/1" || r.Totals["fetched_bytes"] != 1572864 {
		t.Fatalf("bad report %+v", r.Totals)
	}
	if len(r.Frameworks) != 1 || r.Frameworks[0].Name != "UIKit" || r.Files[0].Opens != 2 {
		t.Fatalf("framework/file dedup failed %+v %+v", r.Frameworks, r.Files)
	}
	if !r.Keychain.Used || !r.Attestation.AppAttest || r.Protection.FairPlay {
		t.Fatalf("capability classification failed %+v %+v %+v", r.Keychain, r.Attestation, r.Protection)
	}
	if len(r.PrivateServices) != 1 || len(r.Missing) != 1 || len(r.APICalls) != 3 {
		t.Fatalf("private/missing/api failed %+v %+v %+v", r.PrivateServices, r.Missing, r.APICalls)
	}
}
