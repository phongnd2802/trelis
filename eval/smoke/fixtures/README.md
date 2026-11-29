# Smoke-eval fixtures

The record/replay proxy's chat and judge fixtures for the CI smoke eval
([#53](https://github.com/phongnd2802/trelis/issues/53)). The embedding role
is answered by the proxy's fake embedding role, so it records nothing here.

The tree is committed: a replay run must never reach a provider. Re-record it
after a prompt, Chunk or model change, then commit the changed files:

```sh
scripts/eval-smoke.sh record
```

A recording replaces the role directories here, so a model change cannot leave
fixtures for two models. `record` needs the chat and judge keys and models in
`.local/models.env` and `.local/eval.env`; `replay` needs no key. A replay miss
writes `misses.jsonl` here, which is ignored by git.
