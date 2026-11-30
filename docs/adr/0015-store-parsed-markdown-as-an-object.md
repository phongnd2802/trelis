# The parsed Markdown is an object under the upload prefix, not a Postgres column

Ingest parses a Source File into Markdown (`ParseResult.MarkdownContent`), splits that text into Chunks, and stores each Chunk's `start_offset` and `end_offset` in runes. #255 keeps that exact Markdown so `GET /documents/{id}/markdown` can serve it and a client can highlight a Chunk without guessing how the parser or the Figure rewrite shaped the text. This ADR records why it is another object in the bucket rather than a column.

## One object under the upload, written by the same parse

The parsed Markdown is stored at `documents/{document_id}/{upload_id}/parsed.md` (ADR-0006's key scheme), written with `text/markdown; charset=utf-8`. `ParseAndChunk` writes it after the Figure links are rewritten and only once the split has Chunks, next to the Figure objects and before the transaction that commits the Chunks. It is therefore the exact byte-for-byte text the splitter saw, so every Chunk's offsets index into it. A retried parse overwrites the same key, exactly as it rebuilds the same Figure keys.

Because the key is under the upload prefix, every existing cleanup path already covers it without new code: `ingest.delete_superseded_uploads` removes a replaced upload's prefix once the new Chunks are committed, the Document delete workflow removes `documents/{document_id}/`, and the #26 reconciler removes prefixes no row refers to.

## Why not Postgres

The parsed Markdown can be as large as the Source File it came from. A `text` column would put that copy in every backup and replication stream and grow vacuum work with content that is read only when a client opens the Document. The bucket already holds the Source File and the Figures, and ADR-0006 already makes every read go through Trelis, so the object store is the cheaper place for one more large blob. The database keeps what it is good at: the Document row, the Chunk rows and their offsets, and the key can be derived from IDs already in the row, so no new column is needed.

## Serving it

`GET /documents/{id}/markdown` uses the same `readableDocument` check as `GET /documents/{id}/file`: a Document the caller cannot read answers the same 404 as one that does not exist, and a malformed ID answers that same 404. The service reads the key of the Document's **current** upload, so a superseded upload's Markdown is never served after a re-upload.

A missing object is not an error: it is the expected state for a Document ingested before #255, or one still pending or failed. The service answers 404 with the distinct message `markdown not stored` and logs it at DEBUG, not ERROR, because the request log already records the 404 at INFO. The handler serves the bytes inline, with no `Content-Disposition`, and always with `X-Content-Type-Options: nosniff`, `Content-Security-Policy: sandbox` and `Cache-Control: private, no-store`, so the Markdown cannot run in the API's origin and a revoked Access List takes effect on the next request.

## No backfill

Older Documents keep answering `markdown not stored` until they are re-uploaded; there is no migration that re-parses Source Files. Re-parsing at startup would spend a parse per Document on text no one may read, and the parser's output for an old file is not guaranteed to match the offsets stored with its Chunks when the parser has changed since. The UI treats the 404 as "no preview for this Document" and falls back.

## Considered Options

- **A `text` column on `documents`.** Rejected: it duplicates a potentially large blob in Postgres, grows backups, replication and vacuum, and needs its own cleanup path next to the prefix-based one that already exists.
- **Re-parse the Source File on every read.** Rejected: it costs a parse per request, and a parser or Figure-selection change would return text the stored offsets no longer index into.
- **Store each Chunk's source slice.** Rejected: it duplicates the text per Chunk and loses the whole-document view the preview needs.
- **Backfill old Documents.** Rejected for now: re-parsing old files is expensive and cannot guarantee offsets that match what was stored at ingest.

## Consequences

- The Markdown object is not in the transaction that commits the Chunks: a failed parse can leave a `parsed.md` under the upload, and a retry overwrites it. The reconciler or the superseded-upload cleanup removes it with the prefix.
- A Document's parsed Markdown follows its current upload, so a re-upload serves the new text and the old text is removed with the old prefix.
- A Document with no object answers 404 `markdown not stored`; clients must treat that as "no preview", not as a failure.
- The route serves text, never HTML: it is inline but always `nosniff`, sandboxed and uncached.
