# App-only mode: one iOS app without the 11 GB firmware download

Status: milestone 1 (design + fwprep primitives). Nothing here boots a real
app yet; the unproven parts are listed at the end.

## Goal

Run a single unencrypted iOS app on Android (or arm64 Linux) without
downloading the full firmware members (10.81 GB for iPhone14,7 /
iOS 27.2.1: System 8.39 GB, OS cryptex 2.42 GB, App cryptex 9 MB,
DeviceTree 52 KB). Realistic target from the reverse-engineering report:
2.5–4 GB downloaded, a 2.3–3.3 GB rootfs, ±1.2–2 GB compressed.

## Why it can work

- `ikernel` already runs one iOS program from a firmware root
  (`kernel/main.cpp`); the first program does not have to be launchd.
  No loader patch is needed to exec an app binary.
- A UIKit app still needs system services around it: launchd,
  backboardd (display/HID), runningboardd, cfprefsd/distnoted/notifyd,
  containermanagerd/lsd/installd, securityd/trustd/keybagd, tccd,
  fontservicesd. fwprep already names this core set
  (`launchdCoreKeepLabels` in `tools/fwprep/launchd.go`) and already
  disables hundreds of other daemons without breaking foreground apps.
- The dyld shared cache is the irreducible core: ±1.17 GB of the
  2.42 GB OS cryptex is cache/dyld that is actually used (the other
  ±1.25 GB is symbols fwprep already discards). The cache cannot be
  cut per framework; subcaches are the smallest unit.
- The AEA reader is random-access per segment
  (`tools/fwprep/aea/reader.go`): only touched segments are decrypted.
  The APFS reader takes any `io.ReaderAt`, and the extractor already
  has an `entryFilter`. So an HTTP Range `io.ReaderAt` over the IPSW
  member on Apple's CDN downloads only the segments that contain
  allowlisted files — no Apple bytes are hosted by us, which keeps the
  distribution clean (manifest + code only, never firmware).

## Lazy segment fetching: first download in the hundreds of MB

The total app-only set is 2.5–4 GB, but the *first* download does not
have to be: fetch only what boot and first launch actually touch, and
pull the rest on demand.

- **Granularity allows it.** Each dyld shared-cache text subcache is
  under 128 MiB (`docs/pacga.md`), and AEA segments are smaller still.
  Boot touches a subset of subcaches (the ones holding launchd,
  backboardd, runningboardd, securityd, cfprefsd and the app's own
  frameworks), not all of them.
- **Initial set (estimate, to be measured by tracing):** the subcaches
  and AEA segments for the core daemons + the app's framework closure,
  dyld, launchd.plist, registry, basic fonts and the app bundle itself.
  Expected order: **a few hundred MB** (roughly 300–800 MB depending on
  the app's framework closure), versus 2.5–4 GB for the full app-only
  set and 10.81 GB today. These are estimates, not measurements; the
  tracing step below is what turns them into numbers.
- **On-demand fetch.** A segment not yet local is fetched with HTTP
  Range from Apple's CDN the first time it is touched (the range
  reader in `tools/fwprep/range_reader.go` is the fetch primitive),
  decrypted, and stored in a local content-addressed segment cache
  keyed by segment hash. Later boots and other apps reuse it; an iOS
  update only fetches segments whose hash changed. The cache is
  size-capped with LRU eviction, and segments pinned by the running
  app are never evicted.
- **Prefetch manifest.** Tracing a full boot + first launch produces
  the initial segment list per app, so the first download is one
  batched set of Range requests, not thousands of stalls. Anything
  tracing missed still works, it just costs one on-demand fetch.
- **Failure mode.** On-demand fetch needs network at first touch;
  offline with an uncached segment means that code path cannot run.
  The initial set must therefore cover boot-to-interactive fully, and
  the UI should say what is being fetched instead of hanging silently.

## Design

1. **Range manifest per app + iOS version.** A manifest lists the
   selected files and the AEA segment index entries they touch. The
   client downloads those segments straight from Apple's CDN with
   HTTP Range, decrypts locally, and assembles a minimal rootfs.
   Segments are cached content-addressed, so a second app reuses the
   shared cache segments and an iOS update is a delta manifest.
2. **fwprep app-only mode.** Extraction of the System volume is
   filtered by a path allowlist (only subtrees a single app needs:
   launchd, core daemon binaries, basic fonts, framework resources
   not in the cache, `/etc`, the Data skeleton). The launchd job
   cache is pruned to the core-keep set plus per-app extras. The IPA
   is installed offline into its container (ad-hoc signature +
   keychain entitlements, mirroring `guest/installer`), so boot does
   not depend on installd having run.
3. **Auto-launch.** A small guest job waits for backboardd, then opens
   the target bundle through LaunchServices so the scene lifecycle is
   normal; SpringBoard stays behind the app. Replacing SpringBoard
   with a minimal FrontBoard host is explicitly out of scope until
   proven necessary.
4. **Per-app tracing.** The allowlist and daemon set come from tracing
   which files a real app opens in a full rootfs, not from guessing:
   a daemon missing from the set hangs its clients in
   `bootstrap_look_up` retry loops instead of failing cleanly.

## Milestone 1 (this branch)

- `tools/fwprep/range_reader.go`: HTTP Range `io.ReaderAt` with a
  block cache and fetch accounting, plus a section wrapper for IPSW
  members. Unit-tested against an `httptest` range server.
- `tools/fwprep/apponly.go`: System-volume allowlist entry filter
  (composes with the existing install filter), allowlist file parser,
  and launchd pruning to core-keep + extras. Unit-tested.
- `fwprep install -app-only [-allowlist FILE] [-keep-daemons a,b]`:
  wires the filter into System extraction and skips the App cryptex.
- `.github/workflows/build-apk.yml`: builds the Android arm64 APK
  (ikernel + fwprep, CPU rendering; no GPU/guest parts) on
  ubuntu-latest and uploads it as an artifact.

## Risks / unproven

- Whether SpringBoard can be absent is unproven; milestone 1 keeps it.
- Many small Range requests to Apple's CDN may be slow or
  rate-limited; segment batching and the local cache must absorb it.
- Missing fonts/resources break apps visually, not with a crash, so
  tracing coverage matters.
- FairPlay/App Store apps remain impossible; unencrypted IPAs only.
- No real app has booted in app-only mode yet, and the range reader
  has not been run against Apple's CDN or a real AEA image.
