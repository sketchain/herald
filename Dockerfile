# syntax=docker/dockerfile:1

# Build stage: cross-compiles natively for the target platform (no QEMU for Go).
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS builder

ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_TIME=unknown

WORKDIR /build
COPY go.mod go.sum ./
RUN go mod download
COPY . .

RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build \
    -trimpath \
    -ldflags="-s -w -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.buildTime=${BUILD_TIME}" \
    -o litmus ./cmd/litmus \
    && mkdir -p /out/data /out/config

# Runtime stage
FROM scratch

COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=builder /build/litmus /litmus
COPY --from=builder /out/ /

# Inside the container Litmus must listen on all interfaces so the published
# port reaches it. Publish it on the host's loopback only (127.0.0.1:8420:8420)
# and put a TLS reverse proxy in front.
# Behind that proxy the container sees the Docker network gateway as the peer,
# not 127.0.0.1: set LITMUS_TRUSTED_PROXIES (see docker-compose.yml) so the
# per-IP OAuth rate limit uses the real client address from X-Forwarded-For.
ENV LITMUS_HOST=0.0.0.0 \
    LITMUS_PORT=8420 \
    LITMUS_DB_PATH=/data/litmus.db

EXPOSE 8420

# /config: litmus.yaml (optional) and the auto-generated OAuth client secrets (secret.<client id>).
# /data:   the SQLite database.
VOLUME ["/data", "/config"]

HEALTHCHECK --interval=30s --timeout=3s --start-period=5s CMD ["/litmus", "health"]

ENTRYPOINT ["/litmus"]
CMD ["serve", "--config", "/config/litmus.yaml"]
