MODULE  := github.com/bkuberek/codeatc
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w \
	-X $(MODULE)/internal/version.Version=$(VERSION) \
	-X $(MODULE)/internal/version.Commit=$(COMMIT) \
	-X $(MODULE)/internal/version.Date=$(DATE)

CMDS := atc-tower atcd atc

.PHONY: build test lint fmt tidy clean snapshot hygiene

build:
	@mkdir -p bin
	@for cmd in $(CMDS); do \
		CGO_ENABLED=0 go build -ldflags '$(LDFLAGS)' -o bin/$$cmd ./cmd/$$cmd || exit 1; \
	done
	@# lab, a symbolic link to atc, kept until v0.4.0 (deployment.md, "Renamed from Lab Console").
	@ln -sfn atc bin/lab

test:
	go test -race ./...

lint:
	golangci-lint run ./...

# The hygiene check over the whole tree (deployment.md, "Hygiene check"), with the private denylist when one is
# configured.
HYGIENE_PATHS ?= .

hygiene:
	scripts/hygiene.sh $(HYGIENE_PATHS)

fmt:
	golangci-lint fmt ./...

tidy:
	go mod tidy

clean:
	rm -rf bin dist coverage.out coverage.html

snapshot:
	goreleaser release --snapshot --clean
