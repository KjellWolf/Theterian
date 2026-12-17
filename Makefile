RELEASE_VERSION ?= 1.0.0

.PHONY: dev test vet build e2e restore-check release-check release-artifacts docker-up docker-down db-migrate

dev:
	DATABASE_TYPE=sqlite go run ./cmd/server

test:
	TMPDIR=$(CURDIR)/tmp go test ./cmd/... ./internal/...

vet:
	TMPDIR=$(CURDIR)/tmp go vet ./cmd/... ./internal/...

build:
	go build -o bin/server ./cmd/server
	go build -o bin/agent ./cmd/agent

e2e:
	npm run test:e2e

release-check: test vet restore-check build e2e release-artifacts

release-artifacts: build
	mkdir -p tmp/release
	cp bin/server bin/agent tmp/release/
	cp bin/server tmp/release/server-v$(RELEASE_VERSION)-linux-amd64
	cp bin/agent tmp/release/agent-v$(RELEASE_VERSION)-linux-amd64
	sha256sum tmp/release/server tmp/release/agent tmp/release/server-v$(RELEASE_VERSION)-linux-amd64 tmp/release/agent-v$(RELEASE_VERSION)-linux-amd64 > tmp/release/SHA256SUMS

restore-check:
	TMPDIR=$(CURDIR)/tmp go test ./internal/db -run TestSQLiteBackupRestoreAndMigrations

docker-up:
	docker compose up -d

docker-down:
	docker compose down

db-migrate:
	go run ./cmd/server