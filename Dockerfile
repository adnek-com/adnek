# syntax=docker/dockerfile:1
# Multi-arch: JS and Go both build on the native build platform; Go cross-compiles (CGO off).
#   docker buildx build --platform linux/amd64,linux/arm64 --build-arg VERSION=1.2.3 -t ghcr.io/adnek-com/adnek:1.2.3 .

# Base images are pinned by digest (reproducible rebuilds, stable provenance); Dependabot (docker) bumps them.
FROM --platform=$BUILDPLATFORM node:24-alpine@sha256:0b019592717d952c939500c73f855a8441f7b6d0b9ad4b4cdcaf086c7de477c4 AS ui
WORKDIR /src
RUN corepack enable
COPY package.json pnpm-lock.yaml pnpm-workspace.yaml ./
COPY web/package.json web/
COPY tracker/package.json tracker/
RUN --mount=type=cache,target=/root/.local/share/pnpm/store \
    pnpm install --frozen-lockfile
COPY web/ web/
COPY tracker/ tracker/
# VERSION is shown in Settings › About (web/vite.config.ts).
ARG VERSION=dev
RUN pnpm --filter @adnek/web build && pnpm --filter @adnek/tracker build

# Pinned to the go.mod minimum: the image sets GOTOOLCHAIN=local, so an older cached 1.26 cannot build.
FROM --platform=$BUILDPLATFORM golang:1.26.12-alpine@sha256:d8fb4fff81351d1107e8cf6e1e542e556dcb78bb55e70631c65813e4a4e685dd AS build
ARG TARGETOS TARGETARCH VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
# Embedded assets must exist before go build.
COPY --from=ui /src/web/dist web/dist
COPY --from=ui /src/tracker/dist tracker/dist
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/adnek ./cmd/adnek \
 && mkdir -p /out/data/nats

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /out/adnek /adnek
# Licence texts: AGPL, the NOTICE and the third-party licences and NOTICEs (also served at /third-party-licenses.txt).
COPY LICENSE NOTICE web/public/third-party-licenses.txt /licenses/
# /data is owned by nonroot so a named volume mounted there inherits writable ownership (embedded NATS).
COPY --from=build --chown=65532:65532 /out/data /data
ENV ADNEK_NATS_DATA_DIR=/data/nats
USER 65532:65532
EXPOSE 8080 9090
ENTRYPOINT ["/adnek"]
CMD ["serve"]
