# syntax=docker/dockerfile:1

# ─── Builder ──────────────────────────────────────────────────────────────────
# Pinned by digest like the runtime stage below: the toolchain compiles the
# binary this pipeline signs and attests, so a moved tag would change the
# artifact the signature vouches for. The digest is golang:1.26.6, matching
# go.mod's `go 1.26.6`, so GOTOOLCHAIN has nothing to download at build time and
# the image genuinely determines the compiler used. Keep the two in step: go.mod
# moved to 1.26.6 to close eight stdlib advisories, and this followed it.
#
# Digest only, no tag: naming both is redundant since the digest wins, and it
# lets the two drift apart into a misleading label. The runtime stage below is
# written the same way.
FROM --platform=$BUILDPLATFORM golang@sha256:0d1d3a794be25f809dd2cb3160d8c73276c4056a9f8242a138e908ddeee7b6b6 AS builder

# TARGETOS/TARGETARCH are provided by buildx for cross-compilation.
ARG TARGETOS
ARG TARGETARCH

# Version injected into github.com/devops-thiago/opsllama/internal/build.Version.
ARG VERSION=dev

WORKDIR /src

# Cache module downloads independently of source changes.
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

# Copy only the source needed to build the binary (keeps the build context
# minimal and avoids pulling in unrelated files).
COPY cmd ./cmd
COPY internal ./internal

# Build a fully static binary (CGO disabled) so it runs on distroless static.
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS="${TARGETOS}" GOARCH="${TARGETARCH}" \
    go build \
      -trimpath \
      -ldflags "-s -w -X github.com/devops-thiago/opsllama/internal/build.Version=${VERSION}" \
      -o /out/opsllama \
      ./cmd/opsllama

# ─── Runtime ──────────────────────────────────────────────────────────────────
FROM gcr.io/distroless/static-debian12@sha256:d093aa3e30dbadd3efe1310db061a14da60299baff8450a17fe0ccc514a16639

# OCI image metadata. Concrete values (source, revision, version, created) are
# overridden at build time by docker/metadata-action labels.
LABEL org.opencontainers.image.title="opsllama" \
      org.opencontainers.image.description="Kubernetes diagnostic and recovery agent powered by local LLMs" \
      org.opencontainers.image.source="https://github.com/devops-thiago/opsllama" \
      org.opencontainers.image.licenses="Apache-2.0" \
      org.opencontainers.image.vendor="Thiago Gonzaga"

COPY --from=builder /out/opsllama /usr/local/bin/opsllama

# Run as uid 65532 (non-root); distroless/static-debian12 defaults to root.
USER 65532:65532

ENTRYPOINT ["/usr/local/bin/opsllama"]
