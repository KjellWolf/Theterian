RELEASE_VERSION ?= 1.0.0

.PHONY: dev test vet build e2e restore-check release-check release-artifacts docker-up docker-down db-migrate

dev:
	DATABASE_TYPE=sqlite go run ./cmd/server

test:
	mkdir -p tmp
	TMPDIR=$(CURDIR)/tmp go test ./cmd/... ./internal/...

vet:
	mkdir -p tmp
	TMPDIR=$(CURDIR)/tmp go vet ./cmd/... ./internal/...

build:
	mkdir -p bin
	BUILD=$$( { go version; { find cmd internal -type f -name '*.go'; printf '%s\n' go.mod go.sum Dockerfile; } | sort -u | xargs sha256sum; } | sha256sum | cut -c1-12) && \
	go build -trimpath -ldflags="-s -w -X thetherian/internal/version.Build=$$BUILD" -o bin/server ./cmd/server && \
	go build -trimpath -ldflags="-s -w -X thetherian/internal/version.Build=$$BUILD" -o bin/agent ./cmd/agent

e2e:
	npm run test:e2e

release-check: test vet restore-check build e2e release-artifacts

release-artifacts: build
	mkdir -p tmp/release
	cp bin/server bin/agent tmp/release/
	cp bin/server tmp/release/server-v$(RELEASE_VERSION)-linux-amd64
	cp bin/agent tmp/release/agent-v$(RELEASE_VERSION)-linux-amd64
	cd tmp/release && sha256sum server agent server-v$(RELEASE_VERSION)-linux-amd64 agent-v$(RELEASE_VERSION)-linux-amd64 > SHA256SUMS

restore-check:
	mkdir -p tmp
	TMPDIR=$(CURDIR)/tmp go test ./internal/db -run TestSQLiteBackupRestoreAndMigrations

docker-up:
	docker compose up -d

docker-down:
	docker compose down

db-migrate:
	go run ./cmd/server