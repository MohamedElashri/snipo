# syntax=docker/dockerfile:1

# ============================================================================
# Build stage
# ============================================================================
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine3.25@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS builder

# Build arguments for target platform (automatically set by Docker Buildx)
ARG TARGETOS
ARG TARGETARCH

# Build arguments for version info
ARG VERSION=dev
ARG COMMIT=unknown

# Install build dependencies
RUN apk add --no-cache git ca-certificates tzdata file

WORKDIR /src

# Copy go mod files first for better layer caching
COPY go.mod go.sum ./
RUN go mod download

# Copy source code
COPY . .

# Verify platform information
RUN echo "Building for TARGETOS=${TARGETOS} TARGETARCH=${TARGETARCH}"

# Build the binary with optimizations
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -mod=readonly \
    -ldflags="-w -s -X main.Version=${VERSION} -X main.Commit=${COMMIT}" \
    -o /snipo \
    ./cmd/server

# Verify the built binary
RUN file /snipo && ls -lh /snipo

# ============================================================================
# Final stage - minimal runtime image
# ============================================================================
FROM alpine:3.25@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e

# Apply Alpine updates available since the base image was built.
# Install ca-certificates and timezone data and create the non-root user.
RUN apk upgrade --no-cache \
    && apk add --no-cache ca-certificates tzdata \
    && adduser -D -u 1000 snipo \
    && mkdir -p /data /tmp \
    && chown -R snipo:snipo /data /tmp

# Copy the binary with proper permissions
COPY --from=builder --chown=root:root --chmod=755 /snipo /snipo
COPY --from=builder /src/docs/openapi.yaml /docs/openapi.yaml

# Work directory
WORKDIR /data

# Add security labels
LABEL org.opencontainers.image.source="https://github.com/MohamedElashri/snipo" \
      org.opencontainers.image.description="Self-hosted snippet manager" \
      org.opencontainers.image.licenses="Affero General Public License v3.0" \
      org.opencontainers.image.vendor="Mohamed Elashri"

# Expose port
EXPOSE 8080

# Health check
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
    CMD ["/snipo", "health"]

# Run as non-root user (snipo: UID 1000)
USER snipo

# Default environment variables
ENV SNIPO_HOST=0.0.0.0 \
    SNIPO_PORT=8080 \
    SNIPO_DB_PATH=/data/snipo.db \
    SNIPO_LOG_FORMAT=json

# Run the server
ENTRYPOINT ["/snipo"]
CMD ["serve"]
