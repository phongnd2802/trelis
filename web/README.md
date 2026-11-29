# Trelis web

The Ask screen for Trelis: ask a question, watch the Pipeline Answer stream
in, and click a citation to read its source Chunk.

## Development

`pnpm` provisions Node 22 from `devEngines`, so no system Node is needed. Run
Trelis on the host with `make dev`, then the Vite dev server in another
terminal:

```sh
make web-dev
```

Open http://localhost:5173. Vite proxies `/api` to Trelis on port 8080 and
strips the prefix.

Get an API key with `trelis admin key create <principal>` (from the repo
root, `go run ./cmd/server admin key create <principal>`), then paste it into
the first screen.

## Compose

`make stack-up` builds the `web` image and serves the app at
http://localhost:3000. nginx serves the built files and proxies `/api` to the
`trelis` service, so the browser only needs one origin.
