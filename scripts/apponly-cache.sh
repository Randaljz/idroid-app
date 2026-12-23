#!/bin/sh
# SPDX-License-Identifier: GPL-3.0-or-later
# App-only rootfs cache: pack/restore a prepared app-only root so a CI run
# does not download and prepare the firmware again (docs/APP-ONLY-CACHE.md).
#
# The packed root contains Apple software. It must only ever be stored in a
# PRIVATE release of a private repository, never in this (public) fork and
# never committed. This script only packs/restores locally; the workflow
# decides where the parts go.
#
# Safety, learned from a runner disk filling to 100% and killing the
# session: pack refuses when free disk is tight, the compressed cache has a
# hard size cap, partial output is removed on failure, and restore verifies
# SHA-256 before extracting.
set -eu

MAX_MB="${APPONLY_CACHE_MAX_MB:-4096}"   # hard cap for the compressed cache
PART_MB=1900                             # GitHub release asset limit is 2 GiB
MIN_FREE_MB="${APPONLY_CACHE_MIN_FREE_MB:-4096}"  # keep this much free after pack

free_mb() { df -Pm "$1" | awk 'NR==2 {print $4}'; }
dir_mb() { du -sm "$1" | awk '{print $1}'; }
die() { echo "apponly-cache: $*" >&2; exit 1; }

cmd_manifest() {
  # manifest ROOT OUT.json -- record what the root was built from: sizes and
  # the app-only marker. Allowlist/daemon labels live in
  # docs/apponly-manifest.json in the repo; this adds the measured part.
  root="$1"; out="$2"
  [ -d "$root" ] || die "no root $root"
  extra=""
  [ -f "$root/System/Library/xpc/.launchd.apponly" ] && \
    extra=$(cat "$root/System/Library/xpc/.launchd.apponly")
  cat > "$out" <<EOF
{
  "schema": "apponly-cache/1",
  "device": "iPhone14,7",
  "ios": "27.2.1",
  "build": "24B156",
  "root_mb": $(dir_mb "$root"),
  "extra_daemons": "$extra",
  "created_utc": "$(date -u +%Y-%m-%dT%H:%M:%SZ)"
}
EOF
  cat "$out"
}

cmd_pack() {
  # pack ROOT OUTDIR -- compressed, split, checksummed cache parts in OUTDIR.
  root="$1"; out="$2"
  [ -d "$root" ] || die "no root $root"
  mkdir -p "$out"
  root_mb=$(dir_mb "$root")
  free=$(free_mb "$out")
  # Compression needs room for the archive beside the root; refuse early
  # rather than fill the disk mid-session.
  need=$(( root_mb / 2 + MIN_FREE_MB ))
  [ "$free" -gt "$need" ] || die "free ${free}MB <= need ${need}MB (root ${root_mb}MB); not packing"
  echo "apponly-cache: root ${root_mb}MB, free ${free}MB, cap ${MAX_MB}MB"
  trap 'rm -f "$out"/rootfs.tar.* "$out"/SHA256SUMS' INT TERM
  if command -v zstd >/dev/null 2>&1; then
    tar -C "$(dirname "$root")" -cf - "$(basename "$root")" | zstd -q -3 | \
      split -b "${PART_MB}M" -d - "$out/rootfs.tar.zst.part-"
  else
    tar -C "$(dirname "$root")" -czf - "$(basename "$root")" | \
      split -b "${PART_MB}M" -d - "$out/rootfs.tar.gz.part-"
  fi
  total=$(dir_mb "$out")
  if [ "$total" -gt "$MAX_MB" ]; then
    rm -f "$out"/rootfs.tar.*
    die "compressed cache ${total}MB over cap ${MAX_MB}MB; discarded, rootfs allowlist must shrink first"
  fi
  (cd "$out" && sha256sum rootfs.tar.* > SHA256SUMS)
  cmd_manifest "$root" "$out/manifest.json"
  echo "apponly-cache: packed ${total}MB in $(find "$out" -name 'rootfs.tar.*.part-*' | wc -l) part(s)"
  df -h "$out"
}

cmd_restore() {
  # restore PARTSDIR DEST_PARENT -- verify and extract; DEST_PARENT/root appears.
  parts="$1"; dest="$2"
  ls "$parts"/rootfs.tar.*.part-* >/dev/null 2>&1 || die "no cache parts in $parts"
  (cd "$parts" && sha256sum -c SHA256SUMS) || die "cache checksum mismatch"
  mkdir -p "$dest"
  free=$(free_mb "$dest")
  packed=$(dir_mb "$parts")
  # Unpacked root is roughly 3x the compressed cache; refuse if it cannot fit
  # with headroom instead of dying halfway through extraction.
  need=$(( packed * 3 + MIN_FREE_MB ))
  [ "$free" -gt "$need" ] || die "free ${free}MB <= need ${need}MB to restore; not extracting"
  echo "apponly-cache: restoring ${packed}MB packed, free ${free}MB"
  if ls "$parts"/rootfs.tar.zst.part-* >/dev/null 2>&1; then
    cat "$parts"/rootfs.tar.zst.part-* | zstd -dq | tar -C "$dest" -xf -
  else
    cat "$parts"/rootfs.tar.gz.part-* | tar -C "$dest" -xzf -
  fi
  [ -d "$dest/root" ] || die "restore produced no root"
  echo "apponly-cache: restored root $(dir_mb "$dest/root")MB"
}

case "${1:-}" in
  manifest) shift; cmd_manifest "$@" ;;
  pack) shift; cmd_pack "$@" ;;
  restore) shift; cmd_restore "$@" ;;
  *) echo "usage: $0 manifest ROOT OUT.json | pack ROOT OUTDIR | restore PARTSDIR DEST_PARENT" >&2; exit 2 ;;
esac
