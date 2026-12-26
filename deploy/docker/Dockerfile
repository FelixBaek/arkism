# Arkism server image: memoryd (API and worker), memory-principal, memory-maintenance and the
# arkism client (for `arkism skill-router --http`, the remote MCP). No desktop parts.
#   docker build -f deploy/docker/Dockerfile -t arkism-server .
FROM golang:1.27.5-bookworm@sha256:d4287285014a0f2664e06158c254c19ac707abbdc2120e66cf6a5b6b6d29ed8f AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 GOTOOLCHAIN=local go build -trimpath \
      -ldflags "-s -w -X github.com/FelixBaek/arkism/internal/buildinfo.Version=${VERSION}" \
      -o /out/ ./cmd/memoryd ./cmd/memory-principal ./cmd/memory-maintenance ./cmd/arkism

FROM debian:bookworm-slim@sha256:e67eeead736ff7bbe258ef088bff683635c561b1fcfefad0806c1df4ab49ce0e
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates curl postgresql-client \
 && rm -rf /var/lib/apt/lists/* \
 && useradd --system --uid 10001 --home /var/lib/arkism arkism \
 && install -d -o arkism -g arkism -m 0700 /var/lib/arkism /var/lib/arkism/secrets /var/lib/arkism/blobs
COPY --from=build /out/ /usr/local/bin/
COPY tools/roles.sql /usr/local/share/arkism/roles.sql
COPY --chmod=0755 deploy/docker/entrypoint.sh /usr/local/bin/arkism-entrypoint
USER arkism
WORKDIR /var/lib/arkism
EXPOSE 8091 8787
ENTRYPOINT ["arkism-entrypoint"]
CMD ["api"]
