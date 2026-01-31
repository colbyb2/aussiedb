# Build stage
FROM golang:1.22-alpine AS builder

WORKDIR /app

# Copy go mod files
COPY go.mod ./

# Download dependencies (if any)
RUN go mod download

# Copy source code
COPY *.go ./
COPY cmd/ ./cmd/
COPY client/ ./client/

# Build the server binary
RUN CGO_ENABLED=0 GOOS=linux go build -o /aussiedb-server ./cmd/aussiedb-server

# Runtime stage
FROM alpine:3.19

# Add non-root user for security
RUN addgroup -S aussie && adduser -S aussie -G aussie

# Create data directory
RUN mkdir -p /data/aussiedb && chown -R aussie:aussie /data

WORKDIR /

# Copy binary from builder
COPY --from=builder /aussiedb-server /aussiedb-server

# Switch to non-root user
USER aussie

# Expose default port
EXPOSE 7654

# Data volume
VOLUME ["/data/aussiedb"]

# Default command
ENTRYPOINT ["/aussiedb-server"]
CMD ["-port", "7654", "-data", "/data/aussiedb"]