# Use package tests unless the validation plan supplies symbol evidence.
# An empty selection or non-Go inputs retains the full check.
GO_TEST := go test -json ./...
ifneq ($(strip $(TEST_FILES)),)
ifeq ($(filter-out %.go,$(TEST_FILES)),)
GO_TEST := go test -json $(sort $(addprefix ./,$(dir $(TEST_FILES))))
ifneq ($(strip $(TEST_SYMBOLS)),)
export FOCUSED_GO_FILES := $(TEST_FILES)
export FOCUSED_GO_SYMBOLS := $(TEST_SYMBOLS)
GO_TEST := go run ./internal/focusedtest/main.go
endif
endif
endif

.PHONY: build test lint lint-ci format generate-languages
build:
	go build ./...
test:
	$(GO_TEST)
lint:
	@test -z "$$(gofmt -l *.go internal forge state errs config git depot worktree fingerprint)" || (gofmt -l *.go internal forge state errs config git depot worktree fingerprint; exit 1)
	go vet ./...
lint-ci: lint
format:
	gofmt -w *.go internal forge state errs config git depot worktree fingerprint
generate-languages:
	go test ./internal/project -run TestLanguageCatalog -update-language-catalog
