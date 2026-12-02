# Tokenizer artifacts

This directory holds the two downloaded pieces of the embedding model's
tokenizer. Nothing here is committed.

- `qwen3-embedding-8b/tokenizer.json` — the pinned
  `Qwen/Qwen3-Embedding-8B` tokenizer at revision
  `1d8ad4ca9b3dd8059ad90a75d4983776a23d44af`, whose tokens Chunk sizes
  count. Its default path is
  `third_party/tokenizers/qwen3-embedding-8b/tokenizer.json` in
  `config/trelis.yaml`, and its SHA-256 is the `sha256` the config pins.
- `lib/<platform>/libtokenizers.a` — the `daulet/tokenizers` v1.27.0 static
  library the `hftokenizers` cgo build links. The Makefile passes its
  directory with `CGO_LDFLAGS=-L…`.

Run `make tokenizer` (or `scripts/fetch-tokenizer.sh`) to download and verify
both. The script pins each URL and SHA-256, skips a file that already matches,
and refuses a download whose digest or size differs.