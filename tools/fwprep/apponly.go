// SPDX-License-Identifier: GPL-3.0-or-later

package main

// App-only mode (docs/APP-ONLY.md): extract only the System-volume subtrees
// one app needs, and prune launchd's job cache to the core daemons. The
// allowlist here is the starting set; the real per-app list is meant to come
// from tracing which files the app opens in a full rootfs.

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	apfs "github.com/blacktop/go-apfs"
	"github.com/blacktop/go-apfs/types"
	"github.com/blacktop/go-plist"
)

// appOnlyDefaultAllowlist is path prefixes (relative to the System volume
// root, no leading slash) kept in app-only extraction. A prefix keeps the
// whole subtree under it. Deliberately absent: Applications (bundled apps),
// wallpapers/posters, Siri/AI, iCloud/Store/Wallet, telephony, Spotlight,
// telemetry, PreferenceBundles, sounds and dictionaries.
var appOnlyDefaultAllowlist = []string{
	"sbin",                         // launchd
	"usr/lib",                      // dyld and non-cache libraries
	"usr/libexec",                  // core daemon binaries
	"usr/share",                    // zoneinfo and other small data
	"System/Library/xpc",           // launchd.plist job cache
	"System/Library/LaunchDaemons", // job plists the cache was built from
	"System/Library/LaunchAgents",
	"System/Library/Frameworks",        // resources; code is in the shared cache
	"System/Library/PrivateFrameworks", // resources; pruned further by tracing later
	"System/Library/CoreServices",      // SystemVersion.plist, SpringBoard host bits
	"System/Library/Fonts",             // basic fonts (full set is a tracing decision)
	"System/Library/Caches",            // includes the dyld cache dir on watch-style layouts
	"System/Cryptexes",                 // mount points for the OS cryptex
	"etc",
	"private/etc",
	"private/var", // Data skeleton restore leaves behind
	"var",
	"tmp",
}

// parseAllowlist reads one path prefix per line; blank lines and #-comments
// are ignored, leading/trailing slashes are trimmed.
func parseAllowlist(r io.Reader) ([]string, error) {
	var out []string
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = path.Clean("/" + line)[1:]
		if line == "" || line == "." {
			return nil, fmt.Errorf("allowlist: bad path %q", sc.Text())
		}
		out = append(out, line)
	}
	return out, sc.Err()
}

// allowlistKeeps reports whether rel (a path relative to the volume root)
// survives: it is under an allowlisted prefix, or it is an ancestor
// directory of one (so the walker can still descend to it).
func allowlistKeeps(allow []string, rel string, isDir bool) bool {
	for _, prefix := range allow {
		if rel == prefix || strings.HasPrefix(rel, prefix+"/") {
			return true
		}
		if isDir && strings.HasPrefix(prefix, rel+"/") {
			return true
		}
	}
	return false
}

// appOnlyEntries wraps a base entryFilter (the install filter, which drops
// cache symbols) with the allowlist: entries outside it never reach disk,
// which is also what keeps their AEA segments from being fetched at all
// once extraction reads through the range reader.
func appOnlyEntries(base entryFilter, allow []string) entryFilter {
	return func(dir string, entries []apfs.Entry) []apfs.Entry {
		if base != nil {
			entries = base(dir, entries)
		}
		return slices.DeleteFunc(entries, func(e apfs.Entry) bool {
			rel := e.Name
			if dir != "" {
				rel = dir + "/" + e.Name
			}
			return !allowlistKeeps(allow, rel, e.Type == uint16(types.DT_DIR))
		})
	}
}

// appOnlyKeepLabels is the launchd label set kept in app-only mode: the
// core-keep daemons fwprep already refuses to defer, plus per-app extras
// found by tracing.
func appOnlyKeepLabels(extra []string) map[string]bool {
	keep := make(map[string]bool, len(launchdCoreKeepLabels)+len(extra))
	for label := range launchdCoreKeepLabels {
		keep[label] = true
	}
	for _, label := range extra {
		if label = strings.TrimSpace(label); label != "" {
			keep[label] = true
		}
	}
	return keep
}

// pruneLaunchdDocAppOnly deletes every LaunchDaemons job whose label is not
// kept, and (unless keepAppExt) all AppExtensions. Unlike pruneLaunchdDocWith (which only
// disables a known list and defers the rest), app-only removes the rest:
// their binaries are not extracted either, so a job left behind would only
// crash-loop. Returns how many jobs were removed.
func pruneLaunchdDocAppOnly(doc map[string]any, extra []string, keepAppExt bool) int {
	keep := appOnlyKeepLabels(extra)
	removed := 0
	if lds, ok := doc["LaunchDaemons"].(map[string]any); ok {
		for key, rawJob := range lds {
			job, ok := rawJob.(map[string]any)
			if !ok {
				continue
			}
			label, _ := job["Label"].(string)
			if !keep[label] {
				delete(lds, key)
				removed++
			}
		}
	}
	if appex, ok := doc["AppExtensions"].(map[string]any); ok && !keepAppExt {
		removed += len(appex)
		doc["AppExtensions"] = map[string]any{}
	}
	return removed
}

// pruneLaunchdCacheAppOnly rewrites the root's launchd job cache keeping
// only core + extra daemons. It runs after prepareData's ordinary prune;
// a later ordinary prune from launchd.plist.orig would undo it, so the
// marker file records that this root is app-only for that integration.
func pruneLaunchdCacheAppOnly(root string, extra []string, keepAppExt bool) error {
	xpcDir := filepath.Join(root, "System/Library/xpc")
	cachePath := filepath.Join(xpcDir, "launchd.plist")
	raw, err := os.ReadFile(cachePath)
	if err != nil {
		return fmt.Errorf("app-only launchd: %w", err)
	}
	var doc map[string]any
	if _, err := plist.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("app-only launchd: unmarshal: %w", err)
	}
	removed := pruneLaunchdDocAppOnly(doc, extra, keepAppExt)
	out, err := plist.Marshal(doc, plist.BinaryFormat)
	if err != nil {
		return fmt.Errorf("app-only launchd: marshal: %w", err)
	}
	if err := writeLaunchdCache(cachePath, out); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "fwprep: app-only launchd: removed %d jobs\n", removed)
	marker := strings.Join(extra, ",") + "\n"
	if keepAppExt {
		marker += "keep-appextensions\n"
	}
	return os.WriteFile(filepath.Join(xpcDir, ".launchd.apponly"),
		[]byte(marker), 0o644)
}
