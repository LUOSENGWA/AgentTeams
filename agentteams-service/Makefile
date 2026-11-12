GO ?= go

.PHONY: build test vet fmt-check run

build:
	$(GO) build ./...

test:
	$(GO) test ./...

vet:
	$(GO) vet ./...

fmt-check:
	@files=$$(gofmt -l .); if [ -n "$$files" ]; then echo "not gofmt-clean:"; printf '%s\n' $$files; exit 1; fi

run:
	$(GO) run ./cmd/agentteams-service $(ARGS)
