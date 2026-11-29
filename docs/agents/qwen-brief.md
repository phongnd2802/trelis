# Standing rules for a Qwen brief

`scripts/qwen.sh send` puts this file in front of every prompt. A ticket brief or a review round then only says what is specific to it.

## Every change

- Stay in the scope of the brief. Add a dependency only when the brief names it.
- Write each test before its code and watch it fail first.
- Scratch files and fake servers go in `.scratch/` inside the repo. A smoke test against the dev stack runs in its own `scripts/smoke-env.sh` instance. Call no real model and no running Trelis unless the brief or the browser check below asks for it.
- Leave `.local/` as it is; the browser check below may read the `eval` key from it.
- Leave committing and pushing to Claude: finish with the working tree changed and unstaged.

## Before you reply

Run the checks for what you changed, and report them as passing:

- Go: `make lint vet test`, plus `make test-integration` when `internal/integration/` changed.
- `eval/`: `make eval-lint eval-test` and `make lint`. When a report render changes on purpose, rewrite the golden files with `TRELIS_EVAL_UPDATE_GOLDEN=1 make eval-test` and say so.
- `web/`: `make web-lint web-test` and `cd web && pnpm build`, then check the UI in a browser as below whenever the change alters what a screen renders.

## Checking the UI in a browser

jsdom has no layout, so the web tests miss overlap, clipping and overflow. Look at the screens yourself with the Playwright MCP, against the real dev Trelis:

- Trelis must already answer on http://localhost:8080 (`make dev`); if it doesn't, say so in your reply instead of starting it. Start Vite on a free port: `cd web && pnpm dev --port <port> --strictPort`; it proxies `/api` to that Trelis.
- Sign in with `TRELIS_API_KEY` from `.local/eval.env` (the `eval` Principal, which can read the Benchmark Corpus, so answers come with real citations). Read it with a command that passes it straight to the browser, and never print it, echo it, write it to a file or put it in your reply. The answers call the real models, so ask only the few questions the check needs.
- Walk through each screen the change touches, and the interactions it changes, at 1280×800 and at 375×812, in the light and the dark theme. Look for content hidden under a panel or sheet, text cut off, a horizontal scrollbar, controls you can't reach or click, and unreadable contrast. Read the browser console for errors and warnings.
- Fix what you find and look again. Save the final screenshots in `.scratch/` and list them in your reply with what each shows. Sign out and stop Vite when you are done.

Reply with a short summary: the files changed, the tests added, and anything you were unsure of.
