# syntax=docker/dockerfile:1.7
FROM golang:1.23-bookworm AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
ARG VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod \
    CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/agentbridge ./cmd/agentbridge

FROM debian:bookworm-slim
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    && useradd --create-home --uid 10001 agentbridge \
    && mkdir -p /data /workspace \
    && chown -R agentbridge:agentbridge /data /workspace
COPY --from=builder /out/agentbridge /usr/local/bin/agentbridge
COPY configs/docker.yaml /etc/agentbridge/config.yaml
USER agentbridge
WORKDIR /workspace
ENTRYPOINT ["agentbridge"]
CMD ["server", "--config", "/etc/agentbridge/config.yaml"]
