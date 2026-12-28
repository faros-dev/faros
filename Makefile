SHELL := /bin/bash

ROOT := $(shell pwd)
TOOLS_BIN := $(ROOT)/hack/tools/bin

# Pinned tool versions. Change here, then run `make proto`.
PROTOC_VERSION := 36.2
PROTOC_GEN_GO_VERSION := v1.36.12
PROTOC_GEN_GO_GRPC_VERSION := v1.6.2
GRPC_GATEWAY_VERSION := v2.34.0
GOOGLEAPIS_COMMIT := master

UNAME_S := $(shell uname -s)
UNAME_M := $(shell uname -m)
ifeq ($(UNAME_S),Darwin)
PROTOC_OS := osx
else
PROTOC_OS := linux
endif
ifeq ($(UNAME_M),arm64)
PROTOC_ARCH := aarch_64
else ifeq ($(UNAME_M),aarch64)
PROTOC_ARCH := aarch_64
else
PROTOC_ARCH := x86_64
endif

PROTOC := $(TOOLS_BIN)/protoc
# Sorted: the order of the files decides the order of the merged Swagger
# spec, and find's order differs between filesystems.
PROTO_FILES := $(shell find api/proto -name '*.proto' 2>/dev/null | LC_ALL=C sort)

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -X github.com/faros-dev/faros/pkg/version.Version=$(VERSION)

.PHONY: all
all: build

## Tools

$(PROTOC):
	@mkdir -p $(TOOLS_BIN) hack/tools/protoc
	curl -sSfL -o hack/tools/protoc/protoc.zip \
		https://github.com/protocolbuffers/protobuf/releases/download/v$(PROTOC_VERSION)/protoc-$(PROTOC_VERSION)-$(PROTOC_OS)-$(PROTOC_ARCH).zip
	cd hack/tools/protoc && unzip -qo protoc.zip && rm protoc.zip
	ln -sf ../protoc/bin/protoc $(PROTOC)

$(TOOLS_BIN)/protoc-gen-go:
	GOBIN=$(TOOLS_BIN) go install google.golang.org/protobuf/cmd/protoc-gen-go@$(PROTOC_GEN_GO_VERSION)

$(TOOLS_BIN)/protoc-gen-go-grpc:
	GOBIN=$(TOOLS_BIN) go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@$(PROTOC_GEN_GO_GRPC_VERSION)

$(TOOLS_BIN)/protoc-gen-grpc-gateway:
	GOBIN=$(TOOLS_BIN) go install github.com/grpc-ecosystem/grpc-gateway/v2/protoc-gen-grpc-gateway@$(GRPC_GATEWAY_VERSION)

$(TOOLS_BIN)/protoc-gen-openapiv2:
	GOBIN=$(TOOLS_BIN) go install github.com/grpc-ecosystem/grpc-gateway/v2/protoc-gen-openapiv2@$(GRPC_GATEWAY_VERSION)

.PHONY: tools
tools: $(PROTOC) $(TOOLS_BIN)/protoc-gen-go $(TOOLS_BIN)/protoc-gen-go-grpc $(TOOLS_BIN)/protoc-gen-grpc-gateway $(TOOLS_BIN)/protoc-gen-openapiv2

## Vendored third-party protos (google/api, openapiv2 options). Committed; rerun to update.
.PHONY: proto-deps
proto-deps:
	@mkdir -p third_party/google/api third_party/protoc-gen-openapiv2/options
	for f in annotations http field_behavior; do \
		curl -sSfL -o third_party/google/api/$$f.proto \
			https://raw.githubusercontent.com/googleapis/googleapis/$(GOOGLEAPIS_COMMIT)/google/api/$$f.proto; \
	done
	for f in annotations openapiv2; do \
		curl -sSfL -o third_party/protoc-gen-openapiv2/options/$$f.proto \
			https://raw.githubusercontent.com/grpc-ecosystem/grpc-gateway/$(GRPC_GATEWAY_VERSION)/protoc-gen-openapiv2/options/$$f.proto; \
	done

## Code generation

.PHONY: proto
proto: tools
	@rm -rf api/gen && mkdir -p api/gen api/openapi
	PATH=$(TOOLS_BIN):$$PATH $(PROTOC) \
		-I api/proto -I third_party -I hack/tools/protoc/include \
		--go_out=api/gen --go_opt=paths=source_relative \
		--go-grpc_out=api/gen --go-grpc_opt=paths=source_relative \
		--grpc-gateway_out=api/gen --grpc-gateway_opt=paths=source_relative \
		--openapiv2_out=api/openapi \
		--openapiv2_opt=allow_merge=true,merge_file_name=faros,json_names_for_fields=true \
		$(PROTO_FILES)

# Fails when generated code is out of date with the protos: the Go, gateway
# and Swagger output, and the UI's types generated from the Swagger spec.
.PHONY: verify-proto
verify-proto: proto
	cd ui && npm run gen
	@git diff --exit-code -- api/gen api/openapi ui/src/api/schema.ts || \
		{ echo "generated code is stale: run 'make proto && (cd ui && npm run gen)' and commit the result"; exit 1; }

# The diagrams in README.md and DEVELOPERS.md, light and dark, into
# docs/images/. Edit hack/docs/diagrams.py, not the SVGs.
.PHONY: diagrams
diagrams:
	python3 hack/docs/diagrams.py

## Build

# npm ci when there is a lockfile and no node_modules (CI, fresh clones);
# otherwise the faster incremental install.
.PHONY: ui
ui:
	cd ui && if [ -d node_modules ]; then npm install --no-audit --no-fund; else npm ci --no-audit --no-fund; fi && npm run build

.PHONY: build
build: ui build-go

# Go only. Needs ui/dist to exist (run `make ui` once).
.PHONY: build-go
build-go:
	go build -ldflags "$(LDFLAGS)" -o bin/faros ./cmd/faros

# The binaries a server hands out for /install.sh, in build/downloads. Needs
# ui/dist to exist (run `make ui` once). Try them with:
#   bin/faros server --downloads-dir build/downloads ...
.PHONY: downloads
downloads:
	OUT=build/downloads VERSION=$(VERSION) hack/build-downloads.sh

## Checks

# Unit tests. The store's tests are skipped here; see test-db.
.PHONY: test
test:
	go test -race ./...

# Everything, with the store's tests running against a throwaway Postgres.
.PHONY: test-db
test-db:
	hack/with-postgres.sh go test -race ./...

# The UI's unit tests. Node strips their types, so Node 22.18 or newer runs them.
.PHONY: test-ui
test-ui:
	cd ui && npm test

.PHONY: fmt-check
fmt-check:
	@out="$$(gofmt -l cmd pkg api/openapi ui/embed.go)"; \
		if [ -n "$$out" ]; then echo "not gofmt-ed:"; echo "$$out"; exit 1; fi

.PHONY: lint-chart
lint-chart:
	helm lint deploy/chart -f deploy/chart/values-dev.yaml
	helm lint deploy/chart --set database.url=postgres://example --set encryptionKey=x
	helm lint deploy/agent-chart --set server=https://faros.example.com

# What CI runs on every pull request, and what to run before opening one.
# The UI is built first: the Go binary embeds it.
.PHONY: verify
verify: ui test-ui fmt-check verify-proto lint-chart
	go vet ./...
	go build ./...
	$(MAKE) test-db

# The production image, as CI builds it.
IMAGE ?= ghcr.io/faros-dev/faros:$(VERSION)
RUNNER_IMAGE ?= ghcr.io/faros-dev/faros-runner:$(VERSION)
.PHONY: image
image:
	docker build -t $(IMAGE) --build-arg VERSION=$(VERSION) .

# What a cluster agent starts for each review: the binary, git and the harness.
.PHONY: image-runner
image-runner:
	docker build --target runner -t $(RUNNER_IMAGE) --build-arg VERSION=$(VERSION) .

## Local development

KIND_CLUSTER := faros
# The dev cluster gets its own kubeconfig, so creating it never changes the
# current context in ~/.kube/config.
DEV_KUBECONFIG := $(ROOT)/.tilt-dev/kubeconfig

.PHONY: kind-up
kind-up:
	@mkdir -p .tilt-dev
	kind get clusters | grep -qx $(KIND_CLUSTER) || kind create cluster --name $(KIND_CLUSTER) --kubeconfig $(DEV_KUBECONFIG)
	@test -f $(DEV_KUBECONFIG) || kind export kubeconfig --name $(KIND_CLUSTER) --kubeconfig $(DEV_KUBECONFIG)

.PHONY: kind-down
kind-down:
	kind delete cluster --name $(KIND_CLUSTER) --kubeconfig $(DEV_KUBECONFIG)

# Creates a public relay channel on smee.io so GitHub can deliver webhooks to
# this machine, and records its URL for the Tiltfile. Webhook payloads pass
# through smee.io, a third-party service: use it for test repositories only.
# Run before creating the GitHub App, because the app is created with this URL.
.PHONY: dev-webhook-relay
dev-webhook-relay:
	@mkdir -p .tilt-dev
	@test -s .tilt-dev/webhook-url || { \
		url=$$(curl -sSI https://smee.io/new | awk 'tolower($$1)=="location:" {print $$2}' | tr -d '\r'); \
		test -n "$$url" || { echo "could not create a relay channel"; exit 1; }; \
		echo "$$url" > .tilt-dev/webhook-url; }
	@echo "webhook relay: $$(cat .tilt-dev/webhook-url)"
	@echo "Tilt picks this up on its next reload."

.PHONY: tilt-up
tilt-up: kind-up
	KUBECONFIG=$(DEV_KUBECONFIG) tilt up

# Brings everything up once, waits until it is healthy, then exits. For CI.
.PHONY: tilt-ci
tilt-ci: kind-up
	KUBECONFIG=$(DEV_KUBECONFIG) tilt ci

# Postgres for running the binary directly, without a cluster.
.PHONY: dev-postgres
dev-postgres:
	docker start faros-postgres 2>/dev/null || docker run -d --name faros-postgres \
		-e POSTGRES_USER=faros -e POSTGRES_PASSWORD=faros -e POSTGRES_DB=faros \
		-p 127.0.0.1:5433:5432 postgres:17-alpine

.PHONY: dev-server
dev-server: build-go
	bin/faros server --dev \
		--database-url "postgres://faros:faros@127.0.0.1:5433/faros?sslmode=disable"
