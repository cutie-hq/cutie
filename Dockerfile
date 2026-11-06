# syntax=docker/dockerfile:1
# Build: CGO is required by mattn/go-sqlite3; FTS5 is enabled via build tag.
FROM golang:1.25.11-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=1 go build -tags sqlite_fts5 -trimpath \
      -ldflags "-s -w -X main.version=${VERSION}" -o /out/qtd ./cmd/qtd && \
    CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/qt ./cmd/qt

# Runtime: glibc (for the cgo build), no shell, non-root.
FROM gcr.io/distroless/base-debian12:nonroot
COPY --from=build /out/qtd /out/qt /usr/local/bin/
ENV QT_DATA=/data QT_ADDR=:8080 QT_INTERNAL_ADDR=:9090
VOLUME /data
EXPOSE 8080 9090
USER nonroot
ENTRYPOINT ["/usr/local/bin/qtd"]
CMD ["serve"]
