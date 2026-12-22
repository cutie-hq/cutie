# syntax=docker/dockerfile:1
# Build:  make docker            (or: docker build --build-arg VERSION=$(git describe --always) -t cutie .)
# Run:    see docker-compose.yml and the docs' Docker page
#         (site/src/content/docs/docs/deploy/docker.mdx).

# Web UI: built first, then embedded into the qt binary. Keep Node's major in
# step with .nvmrc.
FROM node:26.15.1-bookworm-slim AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci
COPY web/ ./
# .git is not in the build context: the version comes in as a build arg.
ARG VERSION=dev
RUN CUTIE_VERSION=${VERSION} npm run build

# Build: CGO is required by mattn/go-sqlite3; FTS5 is enabled via build tag.
FROM golang:1.26.11-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
COPY --from=web /web/build/ internal/ui/dist/
ARG VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=1 go build -tags sqlite_fts5 -trimpath \
      -ldflags "-s -w -X main.version=${VERSION}" -o /out/qt ./cmd/qt
# An empty /data for the runtime image to own (distroless has no mkdir/chown).
RUN mkdir /out/data

# Runtime: glibc (for the cgo build), no shell.
#
# All state lives in CUTIE_DATA (/data): system.db plus one SQLite database
# per workspace under tenants/ (each with -wal/-shm files), and attachment
# bytes under blobs/. Mount a host directory or volume there; it must be on
# a local filesystem (SQLite WAL does not work over NFS/SMB).
#
# Runs as 1000:1000, the first user on most Linux hosts, so a directory you
# created is writable as-is (Docker Desktop on macOS ignores bind-mount
# ownership). Otherwise run with --user (Compose: CUTIE_UID/CUTIE_GID) or chown the
# directory to 1000. /data is pre-owned by 1000 so a new named volume works.
FROM gcr.io/distroless/base-debian12:nonroot
COPY --from=build /out/qt /usr/local/bin/
COPY --from=build --chown=1000:1000 /out/data /data
ENV CUTIE_DATA=/data CUTIE_ADDR=:8080 CUTIE_INTERNAL_ADDR=:9090
VOLUME /data
EXPOSE 8080 9090
USER 1000:1000
HEALTHCHECK --interval=15s --timeout=3s --start-period=5s --retries=3 \
  CMD ["/usr/local/bin/qt", "admin", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/qt"]
CMD ["serve"]
