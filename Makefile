GOLANGCI_LINT ?= golangci-lint
GITLEAKS ?= gitleaks
GOVULNCHECK_VERSION ?= v1.11.0
GO_LICENSES_VERSION ?= v2.0.1

.PHONY: build test vet lint vuln secrets licenses snapshot check

build:
	go build -trimpath -o bin/cozystack-mcp ./cmd/cozystack-mcp

test:
	go test -race ./...

vet:
	go vet ./...

lint:
	$(GOLANGCI_LINT) run ./...

vuln:
	go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

# Secret scan over the whole history (.gitleaks.toml).
secrets:
	$(GITLEAKS) git --redact --no-banner .

# Third-party modules and their licences; fails on anything that is not a permissive licence.
licenses:
	go run github.com/google/go-licenses/v2@$(GO_LICENSES_VERSION) check ./... --allowed_licenses=Apache-2.0,BSD-2-Clause,BSD-3-Clause,ISC,MIT
	go run github.com/google/go-licenses/v2@$(GO_LICENSES_VERSION) report ./...

# What a release would build, without publishing (needs goreleaser and syft).
snapshot:
	goreleaser release --snapshot --clean --skip=publish

check: vet test lint vuln secrets
