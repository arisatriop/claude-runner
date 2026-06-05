# syntax=docker/dockerfile:1

# ---- build ----
FROM golang:1.25 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# modernc.org/sqlite is pure Go, so we build a static, CGO-free binary.
RUN CGO_ENABLED=0 go build -o /out/claude-runner ./cmd

# ---- runtime ----
# Bundles git + gh. The `claude` CLI is intentionally NOT included: it carries
# your Anthropic credentials, so you provision it yourself (e.g. via npm) and
# ensure it is on PATH and authenticated. See the README "Running in a container".
FROM debian:stable-slim
RUN apt-get update \
 && apt-get install -y --no-install-recommends git gh ca-certificates openssh-client \
 && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/claude-runner /usr/local/bin/claude-runner
ENV PORT=8081
EXPOSE 8081
ENTRYPOINT ["claude-runner"]
