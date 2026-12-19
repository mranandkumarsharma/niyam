.PHONY: build test crawl export dev db-local eval fmt

build:
	go build -o bin/niyam ./cmd/niyam

test:
	test -z "$$(gofmt -l .)"
	go vet ./...
	go test ./...
	cd worker && npm run typecheck && npm test

fmt:
	gofmt -w .

# A small, polite crawl (about 10-20 minutes at one request per second).
crawl: build
	./bin/niyam crawl --backfill 150 --max-new 150 --refresh 5

export: build
	./bin/niyam export --out data/export.sql

db-local: export
	cd worker && CI=true npx wrangler d1 migrations apply niyam --local && CI=true npx wrangler d1 execute niyam --local --file ../data/export.sql

dev: db-local
	cd worker && npx wrangler dev

eval: build
	./bin/niyam eval --api http://localhost:8787 -v
