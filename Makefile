MODULE  := github.com/bkuberek/codeatc
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w \
	-X $(MODULE)/internal/version.Version=$(VERSION) \
	-X $(MODULE)/internal/version.Commit=$(COMMIT) \
	-X $(MODULE)/internal/version.Date=$(DATE)

CMDS := atc-tower atcd atc

.PHONY: build test test-group test-browser stress lint fmt tidy clean snapshot hygiene

build:
	@mkdir -p bin
	@for cmd in $(CMDS); do \
		CGO_ENABLED=0 go build -ldflags '$(LDFLAGS)' -o bin/$$cmd ./cmd/$$cmd || exit 1; \
	done
	@# lab, a symbolic link to atc, kept until v1.0.0 (deployment.md, "Renamed from Lab Console").
	@ln -sfn atc bin/lab

test:
	go test -race ./...

# With TEST_JSON set, as in CI, scripts/testreport runs go test with -json: it writes the stream to that file, prints
# what go test alone would, and summarizes the failed and the 10 slowest tests under the heading TEST_TITLE, in the log
# and in $GITHUB_STEP_SUMMARY (deployment.md, "Continuous integration").
TEST_JSON ?=
TEST_TITLE ?= Tests
GOTEST = $(if $(TEST_JSON),go run ./scripts/testreport -json '$(TEST_JSON)' -title '$(TEST_TITLE)' -- go test -json,go test)

# The packages of one CI job (CONTRIBUTING.md, "CI jobs"): GROUP is unit or system, DATABASE is db (the store's tests,
# on the database ATC_TEST_DATABASE_URL names, SQLite when it is empty) or none.
GROUP ?= unit
DATABASE ?= none

test-group:
	@pkgs=$$(scripts/test-packages.sh $(GROUP) $(DATABASE)) && test -n "$$pkgs" && \
		echo "$(GROUP) ($(DATABASE)):" $$pkgs && $(GOTEST) -race -timeout 20m $$pkgs

# The browser tests, behind the build tag browser (CONTRIBUTING.md, "Browser tests").
test-browser:
	$(GOTEST) -race -timeout 20m -tags browser ./internal/integration/browser/

# The stress gate (CONTRIBUTING.md, "Stress gate"): the tests this branch added or changed, 20 times in a row under
# CPU load. STRESS_ARGS passes options to scripts/stress.sh, such as STRESS_ARGS='-n 50'.
stress:
	scripts/stress.sh $(STRESS_ARGS)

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
