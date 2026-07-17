BINARY := bin/agentbridge
VERSION ?= dev

.PHONY: build test test-race vet fmt clean

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o $(BINARY) ./cmd/agentbridge

test:
	go test ./...

test-race:
	go test -race ./...

vet:
	go vet ./...

fmt:
	gofmt -w cmd internal

clean:
	rm -rf bin
