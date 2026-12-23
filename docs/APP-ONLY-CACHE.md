<!-- SPDX-License-Identifier: GPL-3.0-or-later -->
# App-only rootfs cache

A CI runner is discarded after the job, so a prepared app-only root would be
thrown away and the next run would download (~10.8 GB of firmware members)
and prepare it again. Measured on the first app-only boot run: fetch 103 s,
fwprep 146 s. The cache keeps the prepared root so the next run restores it
instead.

## What is stored where

- **In this repo (no Apple bytes):** `docs/apponly-manifest.json` — the
  allowlist prefixes, the core daemon labels, device/build identity, and the
  cache limits. The per-app AEA segment list comes from tracing
  (docs/TRACE-FORMAT.md); segments are fetched selectively by range from
  Apple's CDN, never hosted here.
- **In a private release of a private repository only:** the packed root
  (`rootfs.tar.zst.part-*`, split under the 2 GiB asset limit, plus
  `SHA256SUMS` and the measured `manifest.json`). The packed root contains
  Apple software. This fork is public, so it must never be uploaded here;
  the boot workflow stores it in `Randaljz/idroid-ubuntu` (private), tag
  `apponly-cache-iphone14-27-2-1`.

## Safety limits (scripts/apponly-cache.sh)

A previous firmware-cache upload filled a runner disk to 100% and killed the
live session. The pack/restore script therefore:

- refuses to pack when free disk is below root/2 + 4 GiB headroom;
- discards the cache when the compressed size exceeds the hard cap
  (`APPONLY_CACHE_MAX_MB`, default 4096) — the current subtree allowlist
  still produces a ~15.8 GB root, so until tracing shrinks it per-file the
  pack step is expected to refuse rather than store an oversized cache;
- refuses to restore when free disk cannot hold roughly 3x the packed size
  plus headroom;
- verifies SHA-256 of every part before extracting;
- runs in the workflow with `continue-on-error` and deletes the packed parts
  before boot, so caching can never kill the session it serves.

## Flow in the boot workflow

1. Restore step first: download the cache parts from the private release,
   verify, extract to `/tmp/data/root`. On a hit, firmware fetch and fwprep
   are skipped entirely.
2. On a miss, fetch + fwprep run as before, then the pack step stores the
   prepared root for the next run (subject to the limits above).
