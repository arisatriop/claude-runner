#!/bin/sh
# Live-reload dev server using air (Go), replacing the old nodemon (Node) setup.
# Install air once with:  go install github.com/air-verse/air@latest
# Config lives in .air.toml.
exec air "$@"
