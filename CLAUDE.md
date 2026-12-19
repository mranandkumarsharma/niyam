# Niyam: instructions for coding sessions

Niyam is a free, open-source search engine and knowledge base for Indian regulation (RBI and SEBI today), with an Ask agent, MCP server, feeds and alerts. Read `README.md`, `docs/ARCHITECTURE.md` (how it works) and `docs/PLAN.md` (scope, status, next steps) before starting work.

## Hard rules
- **Zero spend.** Only free tiers: GitHub Actions (public repo), Cloudflare Workers, D1, static assets, Cron Triggers. Never add a paid service or anything that needs a card. If a design would exceed a free limit (D1: 100k rows written/day, 5 GB; Workers: 100k requests/day, 10 ms CPU), stop and say so.
- **Polite crawling.** Honour robots.txt, at most 1 request per second per host, conditional requests, back off on errors. **Never work around a block** (firewall pages, "Access Denied", captchas, browser-only endpoints): leave that source out and document why. The User-Agent must not contain personal details; an operator may add a contact URL with `NIYAM_CONTACT_URL`.
- **Official source always linked.** Never present text without a link to the official document.
- **Not legal advice.** Every agent answer, summary and API response carries that notice; agents answer only from cited passages.
- **No secrets in the repo.** Keys come from environment variables, GitHub secrets and `wrangler secret`.
- **One schema** (`schema/`) for the pipeline's SQLite and D1. Upserts use `ON CONFLICT DO UPDATE`, never `INSERT OR REPLACE` (it would break the FTS triggers). No PRAGMAs in schema files.

## Conventions
- Go (module at the repo root) for the pipeline; TypeScript with Hono for `worker/`. Standard library first.
- Every source adapter is tested against saved pages in `testdata/`; tests never hit the network.
- Pipeline stages are idempotent and keyed by document id + content hash.
- Pages are rendered with Hono's `html` template (escapes values); only pass trusted, already-escaped strings to `raw()`.
- Before calling a task done: `gofmt -l .` is empty, `go vet ./... && go test ./...`, and `cd worker && npm run typecheck && npm test`.

## Useful commands
- `make crawl`, `make dev`, `make test`.
- `./bin/niyam reindex` after changing enrichment rules; `./bin/niyam eval --api http://localhost:8787 -v` after changing ranking.
