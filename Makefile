# Go parameters
BINARY_NAME=secretapi
BINARY_UNIX=$(BINARY_NAME)
BINARY_CLI_NAME=secret-cli
BINARY_CLI_UNIX=$(BINARY_CLI_NAME)

# Release version: the vX.Y.Z tag on HEAD, else a git describe string
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

# Docker parameters
DOCKER_IMAGE_NAME=secretapi
DOCKER_TAG=latest
DOCKER_HUB_REPO=smallwat3r/secretapi
DOCKER_PLATFORMS=linux/amd64,linux/arm64

.PHONY: all build run test clean fmt lint docker-build docker-run docker-stop docker-release help

help: ## Show this help message
	@echo "Available commands:"
	@awk 'BEGIN {FS = ":.*?## "} /^[a-zA-Z0-9_-]+:.*?## / {printf "  \033[36m%-20s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)

all: build

frontend-build: ## Build the Preact frontend application
	@echo "Building frontend..."
	@cd web && npm ci && npm run build

build: frontend-build ## Build the Go application
	@echo "Building $(BINARY_NAME)..."
	@go build -o $(BINARY_UNIX) ./cmd/server

build-cli: ## Build the Go CLI application
	@echo "Building $(BINARY_CLI_NAME)..."
	@go build -o $(BINARY_CLI_UNIX) ./cmd/secret-cli

run: build ## Build and run the application
	@echo "Running $(BINARY_NAME)..."
	@./$(BINARY_UNIX)

test: ## Run all Go tests
	@echo "Running tests..."
	@go test ./...

clean: ## Remove compiled binaries, build cache, and frontend artifacts
	@echo "Cleaning..."
	@if [ -f $(BINARY_UNIX) ] ; then rm $(BINARY_UNIX); fi
	@if [ -f $(BINARY_CLI_UNIX) ] ; then rm $(BINARY_CLI_UNIX); fi
	@if [ -d "web/node_modules" ] ; then rm -rf web/node_modules; fi
	@if [ -d "web/static/dist" ] ; then rm -rf web/static/dist; fi

fmt: ## Format Go and frontend source files
	@echo "Formatting Go code..."
	@go fmt ./...
	@echo "Formatting frontend code..."
	@cd web && npm run fmt

lint: ## Run linter on Go and frontend code
	@echo "Linting Go code..."
	@golangci-lint run
	@echo "Linting frontend code..."
	@cd web && npm run lint

docker-build: ## Build Docker image for the application
	@echo "Building Docker image..."
	@docker build --build-arg VERSION=$(VERSION) -t $(DOCKER_IMAGE_NAME):$(DOCKER_TAG) .

docker-run: ## Run the application stack with Docker Compose
	@echo "Running with Docker Compose..."
	@docker compose up --build

docker-stop: ## Stop Docker Compose services
	@echo "Stopping Docker Compose services..."
	@docker compose down

docker-release: ## Build and push a multi-platform image, HEAD must be on a vX.Y.Z tag
	@echo "$(VERSION)" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$$' || \
		{ echo "error: docker-release needs a clean checkout of a vX.Y.Z tag, got $(VERSION)"; exit 1; }
	@echo "Releasing $(DOCKER_HUB_REPO) $(VERSION) to Docker Hub..."
	@v=$(VERSION:v%=%); docker buildx build --platform $(DOCKER_PLATFORMS) \
		--build-arg VERSION=$(VERSION) \
		-t $(DOCKER_HUB_REPO):$$v -t $(DOCKER_HUB_REPO):$${v%.*} \
		-t $(DOCKER_HUB_REPO):latest --push .
