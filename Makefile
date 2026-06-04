.PHONY: build run test vet fmt fmt-check lint check

build:
	go build ./...

run:
	go run ./cmd

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -w .

# Fails (non-zero) if any file is not gofmt-clean. Used by CI.
fmt-check:
	@unformatted=$$(gofmt -l .); \
	if [ -n "$$unformatted" ]; then \
		echo "These files are not gofmt-clean:"; echo "$$unformatted"; exit 1; \
	fi

# Run everything CI runs.
check: fmt-check vet build test
