# syntax=docker/dockerfile:1.7
# Trelis with the anydoc engine linked. Three stages: Rust builds the anydoc
# static archive, Go links it with cgo, distroless/cc runs the binary.

FROM rust:1.100.0-bookworm AS anydoc
RUN apt-get update && apt-get install -y --no-install-recommends binutils && rm -rf /var/lib/apt/lists/*
WORKDIR /src
COPY scripts/build-anydoc-lib.sh scripts/
COPY third_party/anydoc-go third_party/anydoc-go
RUN --mount=type=cache,target=/usr/local/cargo/registry \
    --mount=type=cache,target=/src/third_party/anydoc-go/target \
    scripts/build-anydoc-lib.sh

FROM golang:1.27.4-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY third_party/anydoc-go/go.mod third_party/anydoc-go/
RUN --mount=type=cache,target=/go/pkg/mod go mod download
# The tokenizer file and static library are downloaded here, before COPY, so
# a source change does not refetch them. .dockerignore keeps local copies out
# of the context; the layer cache keeps this RUN from repeating.
COPY scripts/fetch-tokenizer.sh scripts/
RUN scripts/fetch-tokenizer.sh
COPY . .
COPY --from=anydoc /src/third_party/anydoc-go/lib third_party/anydoc-go/lib
# .git is dockerignored, so the revision cannot be read here: compose and CI
# pass it in, and `make stack-up` fills it from scripts/revision.sh. The ARG
# sits after the cached layers, so a new revision only rebuilds this RUN.
ARG REVISION=unknown
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=1 CGO_LDFLAGS="-L$(scripts/fetch-tokenizer.sh --print-lib-dir)" \
    go build -tags anydoc,hftokenizers -trimpath \
        -ldflags "-X github.com/phongnd2802/trelis/internal/buildinfo.Revision=${REVISION}" \
        -o /out/trelis ./cmd/server
# /var/log/trelis must exist in the image, owned by nonroot, so a fresh
# trelis-logs volume inherits that ownership (ADR-0008).
RUN install -d -o 65532 -g 65532 /out/logs

FROM gcr.io/distroless/cc-debian12:nonroot
COPY --from=build /out/trelis /trelis
COPY --from=build --chown=65532:65532 /out/logs /var/log/trelis
COPY config/trelis.yaml /etc/trelis/trelis.yaml
# The pinned tokenizer.json, at the path the config's default digests. The
# binary counts Chunk sizes with it, so the file must travel with the image.
COPY --from=build --chown=65532:65532 /src/third_party/tokenizers/qwen3-embedding-8b/tokenizer.json /etc/trelis/tokenizer.json
ENV TRELIS_MODELS_EMBEDDING_TOKENIZER_PATH=/etc/trelis/tokenizer.json
EXPOSE 8080
ENTRYPOINT ["/trelis", "-config", "/etc/trelis/trelis.yaml"]
