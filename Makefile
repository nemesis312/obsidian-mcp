.PHONY: build test test-heavy bench coverage lint deps clean install release release-notes snapshot help

# Binary name
BINARY=obsidian-mcp
VERSION?=$(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")
COMMIT?=$(shell git rev-parse --short HEAD 2>/dev/null || echo "unknown")
DATE?=$(shell date -u +"%Y-%m-%dT%H:%M:%SZ")

# Build flags
LDFLAGS=-ldflags "-s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT) -X main.date=$(DATE)"

help: ## Display this help
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | sort | awk 'BEGIN {FS = ":.*?## "}; {printf "\033[36m%-20s\033[0m %s\n", $$1, $$2}'

build: ## Build the binary
	@echo "Building $(BINARY) version $(VERSION)..."
	@go build -trimpath $(LDFLAGS) -o $(BINARY) ./cmd/obsidian-mcp

test: ## Run the fast tests with -race (what CI runs)
	@echo "Running fast tests..."
	@go test -short -race -timeout 20m ./...

# -p 1 runs one package at a time so the load/adversarial vaults of different
# packages are not held in memory together.
test-heavy: ## Run the full suite with -race, including load/adversarial tests (local only; slow, needs several GB RAM)
	@echo "Running the full suite (slow)..."
	@go test -race -timeout 90m -p 1 ./...

bench: ## Run benchmarks
	@echo "Running benchmarks..."
	@go test -run '^$$' -bench . -benchmem ./internal/...

coverage: ## Run fast tests with coverage
	@echo "Running tests with coverage..."
	@go test -short -race -timeout 20m -coverprofile=coverage.out ./...
	@go tool cover -html=coverage.out -o coverage.html
	@echo "Coverage report written to coverage.html"

clean: ## Remove build artifacts
	@echo "Cleaning..."
	@rm -f $(BINARY)
	@rm -f coverage.out coverage.html
	@rm -rf dist/

# From a checkout this installs the working tree. Without a checkout use the
# module path, which carries the /v2 suffix:
#   go install github.com/nemesis312/obsidian-mcp/v2/cmd/obsidian-mcp@latest
install: ## Install binary to GOPATH/bin (from a checkout)
	@echo "Installing $(BINARY)..."
	@go install -trimpath $(LDFLAGS) ./cmd/obsidian-mcp

release: ## Create a release build (requires goreleaser)
	@echo "Creating release..."
	@goreleaser release --clean

# Same lookup as .github/workflows/release.yml: docs/releases/<tag>.md, else
# docs/releases/<base version>.md (v2.0.0-rc.1 uses v2.0.0.md). Usage:
#   make release-notes TAG=v2.0.0-rc.1
release-notes: ## Print the release notes file for TAG (empty when none)
	@test -n "$(TAG)" || { echo "usage: make release-notes TAG=vX.Y.Z" >&2; exit 2; }
	@tag="$(TAG)"; base="$${tag%%-*}"; base="$${base%%+*}"; \
	for c in "$$tag" "$$base"; do \
		if [ -f "docs/releases/$$c.md" ]; then echo "docs/releases/$$c.md"; exit 0; fi; \
	done; \
	echo "no release notes file for $$tag; goreleaser would use its changelog" >&2

snapshot: ## Create a snapshot release
	@echo "Creating snapshot..."
	@goreleaser release --snapshot --clean

lint: ## Run linters
	@echo "Running linters..."
	@go vet ./...
	@go fmt ./...

deps: ## Download dependencies
	@echo "Downloading dependencies..."
	@go mod download
	@go mod tidy

.DEFAULT_GOAL := help
