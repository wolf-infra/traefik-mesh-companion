# --- Stage 1: Builder ---
# Runs on the build machine and cross-compiles, so arm64 images build without emulating Go.
FROM --platform=$BUILDPLATFORM golang:1.26.12-alpine AS builder

RUN apk add --no-cache git ca-certificates tzdata
WORKDIR /app

# Create the non-root user
RUN adduser -D -u 1000 wolf

COPY go.mod go.sum ./
RUN go mod download
COPY . .

ARG VERSION=dev
ARG TARGETOS TARGETARCH

# Build static binary. /companion, the pre-rename path, stays as a symlink so existing
# health probes keep working through 2.x (dropped in 3.0, #130).
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build \
    -ldflags="-s -w -X main.Version=${VERSION}" \
    -o /out/meshpost ./cmd/meshpost/main.go \
    && ln -s meshpost /out/companion

# --- Stage 2: Final Image ---
FROM scratch

# Transfer user/group (so "USER wolf" works)
COPY --from=builder /etc/passwd /etc/passwd
COPY --from=builder /etc/group /etc/group

# Transfer SSL Certs (Essential for Cloudflare/NetBird)
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/

# Transfer Timezone info
COPY --from=builder /usr/share/zoneinfo /usr/share/zoneinfo
ENV TZ=America/Montreal

# Transfer the binary (copying the directory keeps the /companion symlink)
COPY --from=builder /out/ /

USER wolf

# cmd/meshpost/main.go handles the -health flag
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
    CMD ["/meshpost", "-health"]

ENTRYPOINT ["/meshpost"]