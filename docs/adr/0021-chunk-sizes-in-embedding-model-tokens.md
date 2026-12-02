# Chunk sizes are counted in the embedding model's tokens

Before #274 every Chunk size was a rune count: `chunk_size`, `chunk_overlap`, `min_chunk_size` and `parent_chunk_size` measured `utf8.RuneCountInString`, and only an optional `TokenLimit` approximated tokens with characters-per-token ratios. A 512-rune Chunk is around 115 English tokens but around 140 Vietnamese tokens in the pinned Qwen3 tokenizer, so one configured "size" meant different amounts of the embedding model's input, and the ratio estimate was never checked against the model the operator actually used. #274 makes the embedding model's own tokenizer the unit. This ADR records what that changes, how the tokenizer is loaded, and what stays as it was.

## Sizes are tokens, positions stay runes

`chunker.SplitterConfig` carries a `Tokenizer` whose `Count(text)` is the only size measure the splitter uses. Every place that used to compare a rune count against a configured size now compares `Count(...)`:

- `ChunkSize` bounds a Chunk's `EmbeddingContent`, `ContextHeader` and the blank line included.
- `ChunkOverlap` bounds the tokens repeated from the previous Chunk. The semantic-boundary search still walks runes.
- `MinChunkSize` is the token count under which `merge_peers` fuses a Chunk, and the fused slice is measured in tokens.
- `ParentChunkSize` packs children whose source range counts at most that many tokens.
- The validator's thresholds (one Chunk over twice the target, a Chunk over twice the target, no Chunk at a quarter, and the 12-token tiny Chunk) are token counts.
- `maxProtectedSize` is 2048 tokens, about the old 7500 runes of code.

Offsets are not sizes and stay in runes: `Chunk.Start`, `Chunk.End` and every validator comparison derived from them still index `parsed.md` the way Postgres counts characters. The detection heuristics (`DocProfile.Runes`, the heading-title limit, the forced-cut lookback) also stay rune measures, because they describe text shape rather than a model budget. The `strategy: auto` tier threshold converts the quarter-size token target back to runes with the mixed-script ratio before comparing it to `DocProfile`'s averages.

The invariant the splitter must keep is: every Chunk that is not a whole protected span (or a forced-cut piece of one) has `Count(EmbeddingContent()) <= ChunkSize`. BPE counts are not additive across a boundary, so the merge and table packers count the candidate span they are about to emit, not the sum of its units. Three exceptions stay as they are. First, a whole protected span, or a piece of one a forced cut made, may be over the size; the span cannot be split further without breaking the protection. Second, `sectionBudget`'s half-size floor lets a Chunk whose ContextHeader alone costs over `ChunkSize/2` tokens reach `ChunkSize/2` plus the header cost, because a smaller target would fragment around the header. Third, a table up to the Document's `ChunkSize` is kept whole inside a section whose breadcrumb leaves less room (`caps.table`), so that Chunk may exceed the section's budget; the table is still within the Document's size before the breadcrumb is added.

## The tokenizer is pinned and loaded once

`models.embedding.tokenizer` has three required keys: the model revision `name`, the `tokenizer.json` `path`, and the file's `sha256`. The defaults pin Qwen3-Embedding-8B at `1d8ad4ca9b3dd8059ad90a75d4983776a23d44af`, the file `third_party/tokenizers/qwen3-embedding-8b/tokenizer.json`, and digest `83cdf8c3a34f68862319cb1810ee7b1e2c0a44e0864ae930194ddb76bb7feb8d`. The block applies whether or not the embedding role's base URL is set, because ingest chunks a Document even when it cannot embed it.

The real implementation is `github.com/daulet/tokenizers` v1.27.0, a cgo binding to the Hugging Face tokenizer, behind the `hftokenizers` build tag and `cgo`. It encodes without special tokens, matching the embeddings request: Trelis adds none to the text it sends. The binding needs `libtokenizers.a`; `scripts/fetch-tokenizer.sh` downloads the pinned release archive for linux-amd64, linux-arm64 or darwin-arm64, verifies its SHA-256, and extracts the library where `CGO_LDFLAGS=-L…` finds it. The same script downloads and verifies `tokenizer.json`; neither file is committed. The anydoc archive and `libtokenizers.a` each carry a Rust std built by a different rustc, so both define `rust_eh_personality`; the tagged package's cgo linker flags let the linker keep the first definition.

`tokenizer.Load` reads the file, checks the digest and returns the loaded tokenizer plus `types.TokenizerInfo{Name, SHA256}`. In a build without the tag or without cgo it returns the estimate tokenizer and `types.TokenizerInfo{Name: "estimate"}`. `cmd/server` refuses to start when the tagged build cannot load the file or the digest differs, and logs one warning when it is running the estimate.

## The estimate is a fallback, not a measurement

`EstimateTokenizer.Count` uses the existing characters-per-token table and detects each text's script. It keeps `make build-lite`, library callers and a config with no tokenizer field working, but it is not the model's count and the harness treats it as such: `retrieval run`, `answer run` and `chunking-ablation` refuse a server whose `GET /version` reports `tokenizer.name: "estimate"`, before any paid call, with one line naming `-tags hftokenizers` and `make tokenizer`. A server from before the field reports no tokenizer and is not refused, because its runs already used whatever unit it had.

`GET /version` reports `tokenizer: {name, sha256}` next to the models and the effective chunking config; the estimate omits `sha256`. The eval harness parses the object into `ServerVersion.tokenizer` so a results header carries it typed as well as in `server.raw`.

## Existing Documents are not re-chunked

Changing the unit changes what the configured numbers mean, but it does not change a Document already ingested: its Chunks, embeddings and Parent Chunks stay as stored. There is no migration and no re-ingest. A Document uploaded after the change gets token-sized Chunks; a corpus that mixes both is expected until it is re-ingested deliberately. The eval harness's baselines record the chunking config they ran with, and the tokenizer name and digest travel with the server identity, so a comparison across the change is visible rather than silent.

## Consequences

- Defaults stay 512 / 80 / 128 / 2048, now tokens, so a default chunk of English prose is roughly four times longer than before. Existing ablation baselines that claim 512 must say which unit they used.
- `chunkText`, the text ingest embeds and BM25 indexes, trims `Content` exactly as `chunker.Chunk.EmbeddingContent` does, so the chunker's count is the embedding request's count.
- A cgo build needs `make tokenizer` (or the Docker build's fetch step) before it compiles; the Makefile's linked targets depend on it, and CI caches the files on the fetch script's hash.
- The cgo-dependent real tokenizer and the estimate fallback remain testable separately, and the real counts are pinned by tests that run under `make test-linked`.
- A new embedding model is a new tokenizer pin: a new `name`, file and digest, and a fresh set of baselines.
