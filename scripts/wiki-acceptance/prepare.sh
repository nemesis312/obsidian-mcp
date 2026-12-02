#!/usr/bin/env bash
# Prepare a fresh acceptance workspace for ONE client run.
#
# Usage: scripts/wiki-acceptance/prepare.sh [workdir]
#
# Copies testdata/wiki-acceptance/vault to <workdir>/vault, records the SHA-256
# of every file under raw/ in <workdir>/raw.sha256 and of every file of the
# vault in <workdir>/baseline.sha256, and prints the server settings to use.
# With no workdir a new temporary directory is made. A workdir that already
# holds files is refused, so no state is shared between clients.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo="$(cd "$here/../.." && pwd)"
fixture="${WIKI_ACCEPTANCE_FIXTURE:-$repo/testdata/wiki-acceptance/vault}"
[ -d "$fixture" ] || { echo "prepare: fixture not found at $fixture" >&2; exit 1; }

if [ $# -ge 1 ]; then
  work="$1"
  mkdir -p "$work"
  if [ -n "$(ls -A "$work")" ]; then
    echo "prepare: $work is not empty" >&2
    exit 1
  fi
else
  work="$(mktemp -d "${TMPDIR:-/tmp}/wiki-acceptance.XXXXXX")"
fi
work="$(cd "$work" && pwd -P)"

if command -v sha256sum >/dev/null 2>&1; then
  sha() { sha256sum "$1" | cut -d' ' -f1; }
elif command -v shasum >/dev/null 2>&1; then
  sha() { shasum -a 256 "$1" | cut -d' ' -f1; }
else
  echo "prepare: need sha256sum or shasum" >&2
  exit 1
fi

cp -R "$fixture" "$work/vault"

# Same rules as the checker (scripts/wiki-acceptance/check): only regular files
# are hashed; a symlink, pipe or device is skipped and named (quoted) on stderr;
# a file over 64 MiB is refused.
max_bytes=$((64 * 1024 * 1024))

# "<hash>  <path relative to the vault, with />", sorted by path.
hashes() { # $1 = sub-folder of the vault ("." for all)
  (cd "$work/vault" || exit 1
    find "$1" ! -type f ! -type d -print | sed 's|^\./||' | LC_ALL=C sort | while IFS= read -r f; do
      printf 'prepare: skipping %q: not a regular file\n' "$f" >&2
    done
    find "$1" -type f | sed 's|^\./||' | LC_ALL=C sort | while IFS= read -r f; do
      size=$(wc -c < "$f" | tr -d ' ')
      if [ "$size" -gt "$max_bytes" ]; then
        printf 'prepare: %q is over 64 MiB\n' "$f" >&2
        exit 1
      fi
      printf '%s  %s\n' "$(sha "$f")" "$f"
    done)
}
hashes raw > "$work/raw.sha256"
hashes . > "$work/baseline.sha256"

echo "workdir:      $work"
echo "vault:        $work/vault"
echo "raw hashes:   $work/raw.sha256 ($(wc -l < "$work/raw.sha256" | tr -d ' ') files)"
echo "baseline:     $work/baseline.sha256"
echo
echo "Server settings for the client:"
echo "  --vault $work/vault --readonly-folders=raw"
echo
echo "Checker, after the three prompts:"
echo "  go run ./scripts/wiki-acceptance/check -vault $work/vault -raw-hashes $work/raw.sha256 \\"
echo "    -baseline $work/baseline.sha256 -project demo -ingested alpha-notes.md,beta-notes.md \\"
echo "    -answer $work/answer.txt -transcript $work/transcript.txt"
