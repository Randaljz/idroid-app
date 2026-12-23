// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"strings"
	"testing"

	apfs "github.com/blacktop/go-apfs"
	"github.com/blacktop/go-apfs/types"
)

func TestParseAllowlist(t *testing.T) {
	got, err := parseAllowlist(strings.NewReader("# comment\n\n/sbin/\nusr/libexec\n  etc  \n"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"sbin", "usr/libexec", "etc"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestAppOnlyEntries(t *testing.T) {
	dir := func(name string) apfs.Entry { return apfs.Entry{Name: name, Type: uint16(types.DT_DIR)} }
	reg := func(name string) apfs.Entry { return apfs.Entry{Name: name, Type: uint16(types.DT_REG)} }
	filter := appOnlyEntries(nil, appOnlyDefaultAllowlist)

	// Volume root: Applications and friends go, ancestors of kept paths stay.
	root := filter("", []apfs.Entry{dir("Applications"), dir("System"), dir("usr"), dir("sbin"), reg("mach_kernel")})
	names := map[string]bool{}
	for _, e := range root {
		names[e.Name] = true
	}
	for _, keep := range []string{"System", "usr", "sbin"} {
		if !names[keep] {
			t.Errorf("root lost %s", keep)
		}
	}
	if names["Applications"] || names["mach_kernel"] {
		t.Errorf("root kept %v", names)
	}

	// Inside System/Library: xpc stays, PreferenceBundles goes.
	lib := filter("System/Library", []apfs.Entry{dir("xpc"), dir("PreferenceBundles"), dir("Fonts")})
	names = map[string]bool{}
	for _, e := range lib {
		names[e.Name] = true
	}
	if !names["xpc"] || !names["Fonts"] || names["PreferenceBundles"] {
		t.Errorf("System/Library kept %v", names)
	}

	// Under an allowlisted prefix everything stays.
	kept := filter("usr/libexec", []apfs.Entry{reg("backboardd"), reg("anything")})
	if len(kept) != 2 {
		t.Errorf("usr/libexec kept %d, want 2", len(kept))
	}
}

func TestPruneLaunchdDocAppOnly(t *testing.T) {
	job := func(label string) map[string]any { return map[string]any{"Label": label} }
	doc := map[string]any{
		"LaunchDaemons": map[string]any{
			"a": job("com.apple.backboardd"),
			"b": job("com.apple.securityd"),
			"c": job("com.apple.weatherd"),
			"d": job("com.example.extra"),
		},
		"AppExtensions": map[string]any{"x": job("com.apple.widget")},
	}
	removed := pruneLaunchdDocAppOnly(doc, []string{"com.example.extra"}, false)
	lds := doc["LaunchDaemons"].(map[string]any)
	if len(lds) != 3 {
		t.Fatalf("kept %d jobs, want 3: %v", len(lds), lds)
	}
	if _, ok := lds["c"]; ok {
		t.Fatal("weatherd survived app-only prune")
	}
	if removed != 2 { // weatherd + the one app extension
		t.Fatalf("removed %d, want 2", removed)
	}
	if len(doc["AppExtensions"].(map[string]any)) != 0 {
		t.Fatal("app extensions survived")
	}
}
