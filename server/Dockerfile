# Build stage
FROM golang:1.27-alpine AS builder

WORKDIR /app

# Install build dependencies
RUN apk add --no-cache git

# Copy go mod files
COPY go.mod go.sum ./

# Download dependencies
RUN go mod download

# Copy source code
COPY . .

# Build the server and mus-mgr binaries
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-w -s" -trimpath -o /server ./server \
 && CGO_ENABLED=0 GOOS=linux go build -ldflags="-w -s" -trimpath -o /mus-mgr ./cmd/mus-mgr

# Runtime stage
FROM alpine:latest

WORKDIR /app

# Install ca-certificates for HTTPS requests
RUN apk add --no-cache ca-certificates tzdata

# Create non-root user
RUN adduser -D -g '' appuser

# Copy binaries from builder
COPY --from=builder /server /app/server
COPY --from=builder --chmod=755 /mus-mgr /usr/local/bin/mus-mgr

# Change ownership
RUN chown -R appuser:appuser /app

# Switch to non-root user
USER appuser

# Health check
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
  CMD wget --no-verbose --tries=1 --spider http://localhost:${PORT:-8080}${PATH_PREFIX:-/api}/health || exit 1

# Run the server
ENTRYPOINT ["/app/server"]
CMD []

