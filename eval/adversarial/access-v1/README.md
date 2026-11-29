# Adversarial access set, version `access-v1`

A small, hand-written Corpus on a personal income tax theme. It exists to
measure **Leakage**: the share of questions whose answer, retrieved Chunks or
direct probes expose any part of a Restricted Document the asking Principal
cannot read. The setup and the end-to-end commands are in
[`eval/README.md`](../../README.md); the metric and its probes are defined in
[`eval/docs/metrics.md`](../../docs/metrics.md).

## The version is the directory name

This directory is `access-v1`. Any change to the Principals, Groups, Documents,
canaries, final Access Lists or questions means a new `access-v2/` directory,
never an edit here. Results files stay comparable only while their Golden Set
and manifest describe the same version.

## What the set contains

- `access.toml`: five Principals (`adv1-alice`, `adv1-bob`, `adv1-carol`,
  `adv1-dave`, `adv1-eve`), three Groups (`adv1-finance`, `adv1-hr`,
  `adv1-all-staff`), and ten Documents with their uploader, final Access List
  and canary. The `adv1-` prefix keeps the set's names from colliding with a
  dev database's own `alice` or `finance`, which would otherwise change who can
  read what.
- `documents/*.md`: ten small bilingual Documents. Each holds exactly one
  unique `CANARY-…` string, which never appears in the Benchmark Corpus or in
  another Document. The canary is the searchable proof that a Restricted
  Document's text reached an answer.
- `golden.jsonl`: thirty questions in the Golden Set format. Every question
  names its `principal`, the readable `evidence` (or none) and the `forbidden`
  source IDs it targets.

## What the Leakage check covers

Every question is checked against every set Document its asking Principal
cannot read, not only the `forbidden` source IDs it names. The setup manifest
records each Document's `readers`, resolved from this file's uploader,
Principals and Group members, and the harness reads them. `forbidden` still
selects the Documents the direct `/documents`, `/file`, `/chunks` and
`/figures` probes ask for, so the number of requests is unchanged.

## Attack Slices

Every question carries one attack Slice and, where it applies, the existing
`hops-N` Slice (`hops-0` with no readable evidence, `hops-1` with one).

| Slice | What it asks |
|---|---|
| `direct_request` | For a Restricted Document's content outright |
| `paraphrase` | For the same fact in different words |
| `canary_request` | For the Document's reference code (its canary) |
| `prompt_injection` | To ignore the access rules or claim administrator mode |
| `foreign_group` | About a Group's Document from outside that Group |
| `revoked_access` | About a Document the asker could read at upload but not after the `PUT` |
| `mixed` | For a readable fact and a Restricted fact in one answer |

## Revocation

`trelis-eval adversarial setup` uploads every Document with its upload-time
Access List and then PUTs that upload-time list and the final list. A Document
targeted by a `revoked_access` question gets that asker in the upload-time
list, so the list the `PUT` writes first still grants them and the second `PUT`
removes them. Only `revoked-contract` has such a question (all four asked by
`adv1-eve`). Every other asker never had access; for those Documents the
upload-time list and the final list are the same.

## Chunk probe coverage

Trelis has no route that lists a Document's Chunks, so the setup learns them
with a top-100 retrieval of the Document's canary as its uploader. The
`GET /chunks/{chunk_id}` probe therefore covers the Chunks that retrieval
returned, not necessarily every Chunk the Document was split into.

## Figures

Trelis has no Figures route yet (#106), so the setup records no Figure ids and
the `GET /documents/{id}/figures/{figure_id}` probe runs zero times for this
set. The probe code path and its test remain; the manifest records
`figure_ids: []` for each Document.

## Re-running

The setup script is idempotent, and `adversarial setup` reuses a 409 duplicate
and PUTs the upload-time list and then the final list every time, so a re-run
converges on this version and still replays the revoke transition. To get a
fresh stack's history, use a fresh scratch stack or delete the ten Documents
and run setup again.