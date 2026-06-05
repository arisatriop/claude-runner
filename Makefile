.PHONY: build run dev test vet fmt fmt-check lint check

build:
	go build ./...

run:
	go run ./cmd

# Live-reload dev server (requires air: go install github.com/air-verse/air@latest)
dev:
	air

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -w .

# Static analysis (requires golangci-lint: https://golangci-lint.run/welcome/install/)
lint:
	golangci-lint run ./...

# Fails (non-zero) if any file is not gofmt-clean. Used by CI.
fmt-check:
	@unformatted=$$(gofmt -l .); \
	if [ -n "$$unformatted" ]; then \
		echo "These files are not gofmt-clean:"; echo "$$unformatted"; exit 1; \
	fi

# Run everything CI runs.
check: fmt-check vet build test
