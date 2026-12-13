# syntax=docker/dockerfile:1.27.1@sha256:4edf897a3ffa55b89f906fc8cc78afdb3f1834cc9c7083565e611a8a7d5fe99e
# Brave Frontier private server: static Go binary in a scratch image.
# No game data in the image: it is mounted as a volume (dev) or served through S3.
# SQLite (modernc.org/sqlite) is pure Go: no CGO, scratch is enough.
# Multi-architecture (published image: .github/workflows/release.yml): the build runs
# on the platform of the machine (BUILDPLATFORM) and cross-compiles for the target
# (TARGETOS, TARGETARCH), without emulation; the final stage runs nothing.
# Frontend and Go image pinned by tag AND digest (read with "docker buildx imagetools
# inspect"): a tag moved by the publisher does not change the published image. Dependabot
# (.github/dependabot.yml) proposes the Go image upgrades; changing the tag also means
# changing the digest.

FROM --platform=$BUILDPLATFORM golang:1.27.4-alpine@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS build
ARG TARGETOS TARGETARCH
# Version shown by the admin, the public site and forgeStatus.php (forge.BuildCommit): the release
# workflow passes the release's version; BF_SERVER_COMMIT still overrides it at run time.
ARG BF_VERSION=unknown
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w -X bfserver/internal/forge.BuildCommit=${BF_VERSION}" -o /out/bfserver ./cmd/bfserver
RUN echo 'bf:x:65532:65532:bf:/:/sbin/nologin' > /out/passwd \
 && echo 'bf:x:65532:' > /out/group \
 && mkdir -p /out/data/db /out/data/balance /out/tmp && chmod 1777 /out/tmp

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /out/passwd /out/group /etc/
# /data/db: the SQLite database (named volume: it inherits this owner);
# /data/balance: the balance overlay (BF_BALANCE_ROOT=./balance), written later
# by the web admin (docs/web.md): a named volume there inherits the same owner;
# /tmp: temporary files of SQLite (sorts, indexes) and of import-sqlite; it must
# belong to the server user (otherwise COPY creates the directory as root 0755).
COPY --from=build --chown=65532:65532 /out/data /data
COPY --from=build --chown=65532:65532 /out/tmp /tmp
COPY --from=build /out/bfserver /bfserver
USER 65532:65532
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=3s --start-period=60s CMD ["/bfserver", "healthcheck"]
ENTRYPOINT ["/bfserver"]
CMD ["serve"]
