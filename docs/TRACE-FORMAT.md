# ina-trace/1 — debug trace report format

One JSON report, produced by both sides of the bridge:

- **idroid-app** (app-only branch): fwprep records which AEA/range segments
  were fetched, which rootfs files were extracted/opened, which launchd
  daemons were kept/called, and which frameworks those files belong to.
  The Android app exports the report from Settings → Apps → Debug trace.
- **ios-native-android**: the loader records which frameworks (dylibs) a
  guest imports and which symbols resolved or are still missing, so the
  `missing` list is exactly the next API work queue for the clean-room
  runtime.

No Apple bytes are in a report: only names, paths, offsets and counts.

```json
{
  "format": "ina-trace/1",
  "source": "idroid-app-fwprep | ios-native-android-loader",
  "generated_at": "RFC3339 UTC",
  "app": {"name": "", "bundle_id": "", "path": ""},
  "device": {"model": "iPhone19,7", "os": "27.2.1"},
  "segments": [{"offset": 0, "size": 1048576, "fetched_bytes": 1048576}],
  "files": [{"path": "System/Library/...", "opens": 1}],
  "daemons": [{"label": "com.apple.backboardd", "calls": 1}],
  "frameworks": [{"name": "UIKit", "path": "/System/Library/Frameworks/UIKit.framework/UIKit"}],
  "symbols": [{"name": "_OBJC_CLASS_$_UIView", "framework": "UIKit", "resolved": true}],
  "missing": [{"kind": "symbol|framework|daemon|file", "name": "..."}],
  "totals": {"fetched_bytes": 0, "segments": 0, "files": 0, "daemons": 0,
             "frameworks": 0, "symbols": 0, "missing": 0}
}
```

Rules: arrays may be empty but are always present; entries are deduplicated
by name/path/offset with counts merged; `missing` is the actionable list —
for ios-native-android it names the symbols/frameworks to write next, for
idroid-app it names daemons/files an app touched that app-only dropped.
Consumers must ignore unknown fields (minor additions stay `ina-trace/1`).

## Capability surface (what the app actually uses)

The same report also answers "what does this app touch", so a trace of a
real app shows its surface before anyone tries to run it elsewhere:

```json
  "api_calls": [{"name": "SecItemCopyMatching", "framework": "Security", "calls": 3}],
  "protection": {"fairplay": false, "cryptid": 0, "encrypted_mach_o": 0},
  "attestation": {"app_attest": false, "device_check": false, "secure_enclave": false},
  "keychain": {"used": true, "access_groups": ["group.example"]},
  "private_services": [{"name": "com.apple.private.x", "kind": "mach|xpc|entitlement", "calls": 1}]
```

Detection is by imported symbol/framework/entitlement name only (public
names), never by inspecting Apple code: `DCAppAttestService` /
`DCDevice` mark attestation, `SecItem*` / `SecKey*` mark keychain,
`LC_ENCRYPTION_INFO_64 cryptid=1` marks FairPlay-encrypted Mach-O, and
entitlements or Mach service names containing `.private.` mark private
services. A FairPlay or attestation hit in a trace means that app cannot
run on the clean-room runtime, whatever its API list says.
