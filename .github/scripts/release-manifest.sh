#!/bin/sh
# Writes update.json, which installed copies read to find and check an update.
#
#   release-manifest.sh VERSION BASE_URL DIR
#
# DIR holds the programs, named 9flow-go-OS-ARCH (.exe on Windows). BASE_URL is
# where the files of this version can be downloaded.
set -eu
version=$1 base=$2 dir=$3
cd "$dir"
sum() { if command -v sha256sum >/dev/null; then sha256sum "$1"; else shasum -a 256 "$1"; fi | cut -d ' ' -f 1; }
{
  printf '{\n  "version": "%s",\n  "assets": {' "$version"
  sep=
  for f in 9flow-go-*-*; do
    [ -f "$f" ] || { echo "no programs in $dir" >&2; exit 1; }
    name=${f#9flow-go-}
    printf '%s\n    "%s": {"url": "%s/%s", "sha256": "%s"}' "$sep" "${name%.exe}" "$base" "$f" "$(sum "$f")"
    sep=,
  done
  printf '\n  }\n}\n'
} > update.json.tmp
mv update.json.tmp update.json
for f in 9flow-go-*-*; do printf '%s  %s\n' "$(sum "$f")" "$f"; done > SHA256SUMS
