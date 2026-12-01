# Prompts live as YAML, and a Prompt Version is the hash of its parsed content

Before #263 every prompt a model received was a Go string constant or a `fmt`/`strings.Builder` call in the service or agent package. A prompt change was invisible in config, could not be named in a trace or a report, and the smoke eval's record/replay proxy only noticed it because the request body changed. #263 moves the prompts into the repo as YAML and gives each one a version derived from what it says. This ADR records the format, what a version hashes, why the hash is not over the file bytes, and why Langfuse Prompt Management was rejected.

## One YAML file per prompt, embedded in the binary

`internal/prompts/*.yaml` holds one prompt per file. The file name is the prompt name, and every file is compiled into the binary with `//go:embed`, so a deployment needs no prompt store, no network fetch and no writable volume.

```yaml
name: answer
role: chat
description: Pipeline Answer from numbered sources
variables: [sources, query]
system: >-
  ...
user: |-
  Sources:
  {{range .sources}}[{{.Marker}}] {{.Text}}

  {{end -}}
  Question: {{.query}}
```

- `role` is `chat` (a system and/or user message) or `tool` (the description a built-in tool offers the model).
- `system` and `user` are `text/template` templates. Either may be absent: a tool has only `system`, `agent_max_steps` has only `user`.
- `variables` names the fields of the data the caller passes. The templates are executed with `missingkey=error`, so a missing value fails instead of rendering `<no value>`.
- `description` is for a reader of the file; it is not part of the version.

The Go helpers that build the data stay next to the callers: an answer numbers its sources as `{Marker, Text}`, the rewrite and compact prompts receive history as `{Question, Answer}` with each answer already cut by `ConversationAnswerMaxRunes`. Templates only range and print; no arithmetic or other logic lives in YAML.

The prompts moved are the Pipeline Answer, rewrite, compact, decompose and HyDE prompts, the Agent Answer system prompt with its earlier-conversation summary suffix, the max-steps instruction, and the `chunk_search` and `document_read` tool descriptions. Tool result texts (`"%d chunks found."`), error texts and the tools' JSON parameter schemas are not prompts and stay in Go.

## A Prompt Version hashes parsed content, never file bytes

`Prompt Version` is the first 8 hex characters of the sha256 over a fixed-order JSON encoding of the parsed `name`, `system`, `user` and `variables`, with the variable list sorted. A comment, indentation, a YAML folded-versus-literal rewrite or a reordered `variables` list therefore leaves it unchanged; editing a sentence, adding a placeholder or declaring another variable changes it. Values passed at render time (sources, query, history, a summary) are never part of it, so one version names every answer the prompt can produce.

Hashing the file bytes would make every formatting edit a new version and would tie the version to YAML syntax rather than to what the model reads. Hashing the rendered output would make the version depend on one request's data and change per question.

`Prompt Set Version` is the first 8 hex characters of the sha256 over the sorted `name:version` pairs of the whole set. It names one build's prompt set in a log line (`prompt_set_version` at startup) and gives a later revision or trace one value to compare.

## Startup validation refuses an invalid set

`prompts.Load` parses every file, then checks that the name matches the file name, names are unique, the role is known, at least one side is present, both templates parse, and the set of variables the templates read from the root data equals the declared set. A declared-but-unused variable and an undeclared used one both fail. The variable walk follows `if`, `range` and `with` bodies but counts only fields of the root data, so `.Question` inside `{{range .history}}` is a field of a history turn, not a variable to declare.

`cmd/server/main.go` loads the registry before anything sends a prompt and refuses to start on an error, so a broken template or a missing declaration cannot reach a model. Because the embedded set is validated at startup and by a test, a render failure at a call site is a programming bug, but it still takes the request path: the chat-turn helpers return it, and a Pipeline Answer or a streamed answer reports it like any other failure (the stream ends with its `error` event, because a panic there would kill the process). The error names only the prompt and side, never a value from the data or the template's own message. The two built-in tool descriptions render once when the tool is built and use `prompts.MustRender`, whose panic is safe because construction runs at startup.

## Why not Langfuse Prompt Management

Langfuse can store and serve prompts, and Trelis already exports traces to it. Using it as the prompt source would make every answer depend on a runtime fetch: a Langfuse outage or a misconfigured key would break answering, and a prompt edit would reach production without passing code review or the CI gate. The smoke eval's record/replay proxy keys calls on the request body, so a prompt that lives outside the repo and changes between runs would turn a deterministic replay into misses (or silently score different prompts). Keeping prompts in the repo makes a prompt change a diff, a review and a version in the same build that renders it. Prompt variants for A/B testing are a later epic; versioned YAML with a stable identity is the groundwork they need.

## Considered Options

- **Langfuse Prompt Management.** Rejected: a runtime dependency on Langfuse for every model call, prompt edits outside code review and the CI gate, and no deterministic record/replay.
- **Manual version numbers in each file.** Rejected: easy to forget to bump, and a version that disagrees with the text is worse than none.
- **Keep prompts as Go constants and hash the string.** Rejected: a prompt is data a non-Go change should be able to touch, and the YAML separates the prompt text from the code that supplies its variables.
- **Hash the YAML file bytes.** Rejected: comments and formatting would create versions that change nothing the model reads.
- **Panic on a render error at a call site.** Rejected: a streamed answer renders inside its own goroutine, where only the HTTP middleware has a recover, so a panic would kill the process instead of ending the answer with its error event. Request paths return the error; only construction-time rendering panics.

## Consequences

- A prompt change is a YAML diff with a new Prompt Version and usually a new Prompt Set Version; the golden tests under `internal/prompts/testdata` hold the exact rendered text, so an accidental whitespace change fails the build.
- The record/replay proxy still proves prompts did not change: the replay of `eval/smoke/fixtures` must report no misses.
- A prompt no longer appears in Go source; searching for its text means opening `internal/prompts/<name>.yaml`, and its version is available through `prompts.Version(name)` for traces, reports, the coming revision endpoint (#264) and the model-call span attributes (#265).
- The tool descriptions are prompts with `role: tool`; changing one changes the schema the model sees, so it is versioned like the rest even though it is not a chat message.
- The version is stable across builds with the same content, so two builds that differ only in code share every Prompt Version; they differ in Prompt Set Version only when a prompt changed.
