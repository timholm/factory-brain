# ============================================================
# Stage 1: Build the Go binary
# ============================================================
FROM golang:1.22-bookworm AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -ldflags "-s -w -X main.version=${VERSION}" \
    -o /usr/local/bin/factory-brain .

# ============================================================
# Stage 2: Runtime image with toolchain
# ============================================================
FROM debian:bookworm-slim

RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    git \
    curl \
    gnupg \
    jq \
    && rm -rf /var/lib/apt/lists/*

# kubectl
RUN curl -fsSL "https://dl.k8s.io/release/$(curl -fsSL https://dl.k8s.io/release/stable.txt)/bin/linux/amd64/kubectl" \
    -o /usr/local/bin/kubectl && chmod +x /usr/local/bin/kubectl

# Node.js 22 (for Claude CLI)
RUN curl -fsSL https://deb.nodesource.com/setup_22.x | bash - \
    && apt-get install -y --no-install-recommends nodejs \
    && rm -rf /var/lib/apt/lists/*

# Claude CLI
RUN npm install -g @anthropic-ai/claude-code

# Copy binary from builder
COPY --from=builder /usr/local/bin/factory-brain /usr/local/bin/factory-brain

# Factory data directories
RUN mkdir -p /srv/factory/git /srv/factory/reports

# Non-root user
RUN groupadd -r factory && useradd -r -g factory -d /srv/factory factory
RUN chown -R factory:factory /srv/factory
USER factory

WORKDIR /srv/factory
ENTRYPOINT ["factory-brain"]
