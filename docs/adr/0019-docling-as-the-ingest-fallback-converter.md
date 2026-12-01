# Docling is the ingest fallback for unreadable and scanned Source Files

Anydoc reads a Source File's own text in process. Some PDFs have no text layer at all (a scan), and some files anydoc cannot read; without a fallback those Documents fail ingest and their content is unreachable. #76 sends exactly those files to docling-serve, which OCRs them and returns Markdown plus a DoclingDocument that maps that Markdown back onto pages. This ADR records the trigger, the separate conversion activity, the layout map, and why every PDF does not simply go through Docling.

## The trigger is the parser's decision

`AnydocParser.Parse` returns a typed `*types.NeedsConversionError` with one of two reasons, and only for the four types Docling also reads (`pdf`, `docx`, `pptx`, `xlsx`):

- `anydoc_error` — anydoc failed for any reason except an encrypted document, `anydoc.ErrResourceLimit` and `anydoc.ErrUnavailable`. Those three fail as before: another converter cannot guess a password, cannot exceed the same parser budget, and cannot run when the binding is not linked.
- `scanned` — a PDF whose non-whitespace rune count divided by its page count is below `parsing.docling.min_chars_per_page` (default 50), or a docx/pptx/xlsx whose Markdown is blank.

A `png`, `jpg`, `jpeg`, `tif` or `tiff` Source File does not reach anydoc at all: `FormatRouter.Parse` reports `image` straight away, so the same conversion activity OCRs it with `force_ocr`.

A PDF's page count comes from `github.com/pdfcpu/pdfcpu`'s `api.PageCount` with relaxed validation; a count that fails is treated as one page, so an unreadable-but-convertible scan still falls back. A threshold of `0` never marks a readable PDF as a scan, which is the switch for "only convert what anydoc rejects". The parser records which parser produced the Markdown in `ParseResult.Parser` (`plaintext`, `anydoc` or `docling`), and ingest stores it on the Document in the transaction that commits the Chunks; a re-upload clears it with the other per-upload fields.

## Conversion is its own activity, with a heartbeat and a bound

`ParseAndChunk` reports the reason and stores nothing. The workflow then runs one `ConvertWithDocling` activity, bounded by `parsing.docling.timeout` (default 30m) with a heartbeat timeout of `max(1m, 5 × poll_interval)` and three attempts, and runs `ParseAndChunk` again with the converted Markdown's key. The activity reads the Source File itself, submits it to docling-serve's async API (multipart in `files`, `to_formats=md` and `json`, `do_ocr=true`, `ocr_preset` — the configured `ocr_engine`, under the name the pinned 1.38.2 image prefers — one `ocr_lang` per language, and `force_ocr=true` only when the reason is a scan or an image), polls the task every `poll_interval`, and calls `activity.RecordHeartbeat` on every poll. A conversion that takes minutes therefore cannot time out as long as docling-serve keeps answering, and a worker restart is noticed within a few polls.

Failures are classified once, in the client: a network error, a 5xx, a 429 or a context deadline is retryable; any other 4xx, a `failure` task status or a result status other than `success`/`partial_success` is permanent. A permanent rejection becomes a non-retryable `unparseable_document` with the reason "the Source File could not be parsed", the same reason an unparseable file has always had. Blank Markdown is not a rejection: the conversion succeeded and found no text, so ingest stores it and fails the Document as having no extractable text, exactly as an empty Document fails. When retries run out, the heartbeat or start-to-close timeout fires, or the transport fails in a way no typed application error explains, the Document records exactly **"OCR service unavailable"** — never a response body, a file name or an endpoint in a reader-facing reason. With `parsing.docling.base_url` empty the fallback is off, and such a Source File fails at once with "OCR not configured" (the operator chose not to run OCR); no activity is scheduled.

The workflow carries the timeout and heartbeat values as fields, like the model task queue, because activity options are workflow code. No `workflow.GetVersion` is needed: Trelis has no production deployment, so no run in flight can replay against this code, exactly as the comments on #25 already say.

## The layout map keeps pages, and costs one object

The converted Markdown is stored at `documents/{document_id}/{upload_id}/converted.md` and its layout at `.../layout.json`, next to `parsed.md`, so the existing delete, superseded-upload and reconciler cleanups remove them with the prefix. `ParseAndChunk` then reads `converted.md` and runs exactly the same path as any other parse: the same chunker, the same `parsed.md` bytes (byte-identical to the converted Markdown, so the layout's rune offsets stay valid), the same Figure selection (no images), and each Chunk's `pages` set from the layout entries its `[start_offset, end_offset)` overlaps, sorted and distinct.

`layout.json` is a list of `{start, end, page, bbox}` entries in rune offsets. `docling.Align` builds it by walking the DoclingDocument's `body` tree in reading order, resolving `$ref`s (including nested groups), taking every text item and table, and finding each one's text in the Markdown at or after the cursor of the previous match. Matching folds whitespace runs, backslash escapes and emphasis markers, so Docling's plain text lines up with rendered Markdown. A table is matched by its first cell and widened to the whole pipe-delimited block; an item that cannot be found is skipped and the cursor does not move; an item without provenance is skipped. `bbox` is stored for a future page highlight, though ingest does not read it.

`chunks.pages` is `NULL` for a Chunk parsed directly from the Source File, so old rows and non-Docling Documents read as `null` in JSON. That leaves the page-highlight feature (#271) with pages only for PDFs that went through Docling: anydoc does not expose per-page layout, so a text PDF's Chunks still have no pages. #271 either accepts that gap or a later ticket adds a second layout source.

## Docling is in `compose.dev.yaml`, not in CI

`compose.dev.yaml` runs `quay.io/docling-project/docling-serve-cpu:v1.38.2`, pinned and CPU-only, published on `127.0.0.1:5001`; `compose.yaml` gives Trelis `TRELIS_PARSING_DOCLING_BASE_URL: http://docling:5001` but no `depends_on`, so a slow multi-GB model start never blocks Trelis and a conversion simply retries while the service comes up. CI's compose smoke test uses `compose.no-docling.yaml`, which puts the service under a profile (so it is neither started nor pulled) and sets the base URL empty. `make docling-manual` starts only the Docling service and runs a build-tagged test against the real container and a committed scanned PDF.

## Why not every PDF through Docling

Docling is slower and much heavier than anydoc: a container with OCR models, a task queue and polling, versus an in-process call. A PDF with a good text layer already parses correctly and faster, and sending it through OCR can only add errors. The scan threshold is what distinguishes the two: below it the file has too little text to index, above it the extracted text is the better source. Nor is Docling a replacement for a file anydoc rejects for a reason it cannot fix: encryption, a parser resource limit and a missing binding all keep failing as before, so a misconfiguration does not silently become a slow OCR path.

## Considered Options

- **Run every Source File through Docling.** Rejected: slower, needs a multi-GB service for every upload, and OCR on a text PDF can only lower fidelity.
- **Convert inside `ParseAndChunk`.** Rejected: one activity would need the whole conversion bound, its retries and its heartbeat, and a parse retry would resubmit the file. A separate activity retries the conversion alone and keeps the parse path unchanged.
- **Store pages in `parsed.md` front matter or a sidecar per Chunk.** Rejected: it changes the text `parsed.md` must be byte-identical to, or multiplies objects per Chunk. One layout object under the upload is enough for every Chunk.
- **Treat every anydoc failure as a fallback.** Rejected: an encrypted file, a resource limit and a missing binding are not fixed by another converter, and a missing binding would make every ingest depend on Docling.
- **Make Docling a hard dependency of the stack.** Rejected: a slow model start would block Trelis; an empty base URL must stay a supported deployment.