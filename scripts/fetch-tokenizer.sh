#!/usr/bin/env bash
# Fetch the embedding model's tokenizer and the static library that the
# `hftokenizers` build tag links. Both are large binary artifacts, so neither
# is committed: this script pins each URL and its SHA-256, verifies what it
# downloaded, and leaves the files where the config and cgo look for them.
#
# Usage:
#   scripts/fetch-tokenizer.sh                 # tokenizer.json and libtokenizers.a
#   scripts/fetch-tokenizer.sh --print-lib-dir # print the cgo -L directory
#
# Supported platforms: linux-amd64, linux-arm64, darwin-arm64. Any other
# platform exits with an error naming the supported ones.
set -euo pipefail

repo_root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
tokenizer_dir="$repo_root/third_party/tokenizers"
tokenizer_revision=1d8ad4ca9b3dd8059ad90a75d4983776a23d44af
tokenizer_url="https://huggingface.co/Qwen/Qwen3-Embedding-8B/resolve/$tokenizer_revision/tokenizer.json"
tokenizer_sha256=83cdf8c3a34f68862319cb1810ee7b1e2c0a44e0864ae930194ddb76bb7feb8d
tokenizer_bytes=11422947
tokenizer_path="$tokenizer_dir/qwen3-embedding-8b/tokenizer.json"
tokenizers_version=v1.27.0

case "$(uname -s)-$(uname -m)" in
  Linux-x86_64) platform=linux-amd64 ;;
  Linux-aarch64|Linux-arm64) platform=linux-arm64 ;;
  Darwin-arm64) platform=darwin-arm64 ;;
  *)
    echo "error: unsupported platform $(uname -s)-$(uname -m)." >&2
    echo "Supported: linux-amd64, linux-arm64, darwin-arm64." >&2
    exit 1
    ;;
esac

case "$platform" in
  linux-amd64) lib_sha256=72556cdca798dd4ea7cdaba308e5f0d68a8cb93b67c96edf485b7a0edd7b07f4 ;;
  linux-arm64) lib_sha256=e96545ad05930c26f51f63d932ee6d3bbd32bbed149e102c5290d587a2293067 ;;
  darwin-arm64) lib_sha256=fb84b8b2e349a5952767ffe80ccd862fc44084de47f3b0cc3f0b7c9d4e649cf7 ;;
esac

lib_dir="$tokenizer_dir/lib/$platform"
lib_path="$lib_dir/libtokenizers.a"

if [ "${1:-}" = "--print-lib-dir" ]; then
  printf '%s\n' "$lib_dir"
  exit 0
fi

if [ $# -gt 0 ]; then
  echo "usage: $0 [--print-lib-dir]" >&2
  exit 64
fi

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | cut -d' ' -f1
  else
    shasum -a 256 "$1" | cut -d' ' -f1
  fi
}

download() {
  local url=$1 dest=$2
  if curl -fsSL "$url" -o "$dest"; then
    return 0
  fi
  echo "error: cannot download $url" >&2
  exit 1
}

# Tokenizer file: verified by size and digest, and skipped only when both
# already match.
if [ -f "$tokenizer_path" ] &&
  [ "$(wc -c <"$tokenizer_path" | tr -d ' ')" = "$tokenizer_bytes" ] &&
  [ "$(sha256_file "$tokenizer_path")" = "$tokenizer_sha256" ]; then
  echo "tokenizer: $tokenizer_path is already pinned"
else
  mkdir -p "$(dirname "$tokenizer_path")"
  tmp=$(mktemp "$tokenizer_path.XXXXXX")
  trap 'rm -f "$tmp"' EXIT
  echo "tokenizer: downloading $tokenizer_url"
  download "$tokenizer_url" "$tmp"
  if [ "$(wc -c <"$tmp" | tr -d ' ')" != "$tokenizer_bytes" ]; then
    echo "error: $tokenizer_path has $(wc -c <"$tmp" | tr -d ' ') bytes, want $tokenizer_bytes" >&2
    exit 1
  fi
  got=$(sha256_file "$tmp")
  if [ "$got" != "$tokenizer_sha256" ]; then
    echo "error: $tokenizer_url has sha256 $got, want $tokenizer_sha256" >&2
    exit 1
  fi
  mv "$tmp" "$tokenizer_path"
  trap - EXIT
  echo "tokenizer: wrote $tokenizer_path"
fi

# Static library: the release archive is verified before its member is
# extracted. The library file itself is kept as the marker that the archive
# was unpacked; delete it to force a re-download.
if [ -f "$lib_path" ]; then
  echo "tokenizer: $lib_path is already present"
else
  archive_url="https://github.com/daulet/tokenizers/releases/download/$tokenizers_version/libtokenizers.$platform.tar.gz"
  mkdir -p "$lib_dir"
  tmp_archive=$(mktemp "$tokenizer_dir/libtokenizers.XXXXXX.tar.gz")
  tmp_extract=$(mktemp -d "$tokenizer_dir/extract.XXXXXX")
  trap 'rm -f "$tmp_archive"; rm -rf "$tmp_extract"' EXIT
  echo "tokenizer: downloading $archive_url"
  download "$archive_url" "$tmp_archive"
  got=$(sha256_file "$tmp_archive")
  if [ "$got" != "$lib_sha256" ]; then
    echo "error: $archive_url has sha256 $got, want $lib_sha256" >&2
    exit 1
  fi
  tar -xzf "$tmp_archive" -C "$tmp_extract"
  member=$(find "$tmp_extract" -type f -name libtokenizers.a | head -1)
  if [ -z "$member" ]; then
    echo "error: $archive_url holds no libtokenizers.a" >&2
    exit 1
  fi
  mv "$member" "$lib_path"
  rm -rf "$tmp_extract" "$tmp_archive"
  trap - EXIT
  echo "tokenizer: wrote $lib_path"
fi

echo "tokenizer: ready ($platform)"