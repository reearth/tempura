.PHONY: build run test lint clean docker-build docker-push help generate

# Variables
BINARY_NAME=tempura
VERSION?=$(shell git describe --tags --abbrev=0 2>/dev/null || echo "dev")
COMMIT?=$(shell git rev-parse --short HEAD 2>/dev/null || echo "unknown")
BUILD_TIME?=$(shell date -u '+%Y-%m-%dT%H:%M:%SZ')
DOCKER_IMAGE=tempura
GO=go

# Build flags
VERSION_PKG=github.com/reearth/tempura/internal/version
LDFLAGS=-ldflags "\
	-X $(VERSION_PKG).Version=$(VERSION) \
	-X $(VERSION_PKG).Commit=$(COMMIT) \
	-X $(VERSION_PKG).BuildTime=$(BUILD_TIME)"

help:
	@echo "Usage: make [target]"
	@echo ""
	@echo "Targets:"
	@sed -n 's/^##//p' $(MAKEFILE_LIST) | column -t -s ':' | sed -e 's/^/ /'

generate:
	rm -rf internal/gen/tfplugin5 internal/gen/tfplugin6
	buf generate --template buf.gen.tfplugin5.yaml
	buf generate --template buf.gen.tfplugin6.yaml

build: generate
	$(GO) build $(LDFLAGS) -o bin/$(BINARY_NAME) ./cmd/tempura

run: build
	./bin/$(BINARY_NAME) -config config.yaml -log-level debug

test:
	$(GO) test -v -race -cover ./...

lint:
	golangci-lint run ./...

fmt:
	$(GO) fmt ./...
	goimports -w .

mod:
	$(GO) mod tidy

docker-build:
	docker build \
		--build-arg VERSION=$(VERSION) \
		--build-arg COMMIT=$(COMMIT) \
		--build-arg BUILD_TIME=$(BUILD_TIME) \
		-t $(DOCKER_IMAGE):$(VERSION) .

docker-push:
	docker push $(DOCKER_IMAGE):$(VERSION)
