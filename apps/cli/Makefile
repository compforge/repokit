# Test-only Go selections run by name in the owning package; Node tests run as files.
# Empty or unrecognized selections retain both complete suites.
GO_TEST := go test -json ./...
NODE_TEST_FILES := internal/viewer/*_test.cjs
ifneq ($(strip $(TEST_FILES)),)
ifeq ($(filter-out %.go %_test.cjs,$(TEST_FILES)),)
export FOCUSED_GO_FILES := $(filter %.go,$(TEST_FILES))
export FOCUSED_GO_SYMBOLS := $(TEST_SYMBOLS)
GO_TEST := $(if $(FOCUSED_GO_FILES),go run ../../toolkit/go/internal/focusedtest/main.go)
NODE_TEST_FILES := $(filter %_test.cjs,$(TEST_FILES))
endif
endif

.PHONY: build install test lint lint-ci format
VERSION := $(shell cat ../../VERSION)
LDFLAGS := -X github.com/compforge/repokit/apps/cli/internal/cli.Version=$(VERSION)
build:
	go build -ldflags "$(LDFLAGS)" -o ../../bin/repocli ./cmd/repocli
install:
	go install -ldflags "$(LDFLAGS)" ./cmd/repocli
test:
	@if [ -n "$(NODE_TEST_FILES)" ]; then node --test $(NODE_TEST_FILES); fi
	@$(GO_TEST)
lint:
	node --check internal/viewer/static/app.js
	node --check internal/viewer/static/reading-map.js
	node --check internal/viewer/static/layout.js
	@test -z "$$(gofmt -l cmd internal)" || (gofmt -l cmd internal; exit 1)
	go vet ./...
lint-ci: lint
format:
	gofmt -w cmd internal
