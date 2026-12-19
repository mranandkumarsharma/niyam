# Niyam

**A free, open-source search engine for Indian financial regulation.** Niyam (नियम, "rule") puts RBI and SEBI circulars, master directions, regulations and notifications in one place, links every result to the official document, maps which documents amend, supersede or withdraw others, finds effective dates and deadlines, and answers questions only from cited passages.

It runs entirely on free tiers: GitHub Actions for the crawler, Cloudflare Workers and D1 for the website. No server, no card.

> **Not legal advice.** Text, dates, relations and summaries are extracted automatically and can be wrong or incomplete. Every page links to the official document; rely on that.

## What it does

| | |
|---|---|
| **Search** | Keyword search over the full text and titles with synonyms (KYC ↔ know your customer, NBFC, co-operative/cooperative, -isation/-ization), proximity ranking, filters by regulator, type, regulated entity and date, and exact lookup of reference numbers (`RBI/2026-27/338`, `SEBI/HO/…`). |
| **Documents** | A fast, indexable page per document: official links, status (in force, superseded, withdrawn), summary, amendment graph, dates, obligations checklist (CSV), and the full text with a link to every section. |
| **Amendment graph** | Built from hyperlinks between RBI documents, reference numbers in the text, and the regulators' naming ("… Amendment Directions, 2026"). Each relation shows the sentence it came from. |
| **Deadlines** | Effective dates and compliance deadlines from the text, as a page and as calendar feeds (`.ics`) per regulator or entity type. |
| **Ask Niyam** | Questions answered only from retrieved passages, with every statement cited; citations are checked before the answer is shown, superseded documents are followed to their replacements, and it says "not found" rather than guess. Works without any model (shows the passages) or with a free Gemini/Groq key the user brings. |
| **Alerts** | Atom feed for any search, a Telegram bot (`/watch digital lending`), and signed webhooks. |
| **For agents** | A JSON API and an MCP server (`/mcp`) with `search_regulations`, `find_passages`, `get_document`, `get_amendments` and `list_deadlines`. |

Sources today: **RBI** (notifications, master directions; history is walked back from the newest) and **SEBI** (circulars, master circulars, regulations and other legal documents from its RSS feed and listings, from the day crawling starts). PIB and the Income Tax site block automated access, so they are not crawled; more sources can be added where sites allow it (`internal/source`).

## How it works

```mermaid
flowchart LR
  subgraph GH[GitHub Actions, every 6 hours]
    C[crawl RBI, SEBI<br/>1 request/second, robots.txt] --> X[extract text<br/>HTML, PDF, OCR]
    X --> E[enrich<br/>refs, graph, dates,<br/>obligations, passages]
    E --> DB[(SQLite)]
    DB --> S[summaries<br/>optional LLM]
    DB --> EX[export changes<br/>within D1's free row budget]
  end
  EX --> D1[(Cloudflare D1)]
  D1 --> W[Cloudflare Worker<br/>pages, API, Ask, MCP,<br/>feeds, alerts cron]
  W --> U[people, feed readers,<br/>calendars, Telegram, agents]
```

- **`cmd/niyam`, `internal/`** (Go): the pipeline. `fetch` is a polite HTTP client; `source/rbi` and `source/sebi` are site adapters tested against saved pages; `extract` turns HTML and PDFs (with OCR fallback) into text; `enrich` derives structure with transparent rules; `store` keeps it in SQLite; `export` writes SQL for D1.
- **`schema/`**: one schema for both the local SQLite and D1, with FTS5 full-text tables kept in sync by triggers.
- **`worker/`** (TypeScript, Hono): the website, JSON API, Ask agent, MCP server, feeds, sitemaps and the alerts cron.

More detail in [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

## Run it locally

Needs Go 1.27+, Node 22.5+, and `poppler` (for `pdftotext`) and `tesseract` for SEBI PDFs and scans (`brew install poppler tesseract`, or `apt install poppler-utils tesseract-ocr tesseract-ocr-hin`).

```bash
make crawl          # small crawl of RBI and SEBI into data/niyam.db (polite: takes a few minutes)
make dev            # load it into a local D1 and start the site on http://localhost:8787
```

Or step by step:

```bash
go build -o bin/niyam ./cmd/niyam
./bin/niyam crawl --backfill 100 --max-new 100     # crawl
./bin/niyam stats                                   # what you have
./bin/niyam search "default loss guarantee"         # quick local search
./bin/niyam export --out data/export.sql            # SQL for D1
cd worker && npm ci
CI=true npx wrangler d1 migrations apply niyam --local
CI=true npx wrangler d1 execute niyam --local --file ../data/export.sql
npx wrangler dev
```

Tests: `go test ./...` and `cd worker && npm test`.

## Deploy for free

You need a free Cloudflare account and this repository on GitHub (public, so Actions minutes are unlimited).

1. **Create the database.** `cd worker && npx wrangler login && npx wrangler d1 create niyam`. Put the printed `database_id` in `worker/wrangler.toml`, and set `SITE_URL` there to your site address (for example `https://niyam.<your-subdomain>.workers.dev`).
2. **Deploy the site.** `npx wrangler d1 migrations apply niyam --remote && npx wrangler deploy`.
3. **Let GitHub publish data.** In the repository settings add the secrets `CLOUDFLARE_API_TOKEN` (a token with *D1 Edit* and *Workers Scripts Edit*) and `CLOUDFLARE_ACCOUNT_ID`. Set the variable `DEPLOY_ENABLED=true` to deploy on every push. Then run the **pipeline** workflow once by hand; after that it runs every 6 hours, keeps its database in a GitHub release named `data`, and publishes changes to D1.
4. **Optional extras.**
   - *Ask Niyam with the site's own key*: `npx wrangler secret put LLM_API_KEY` (a free Gemini key from Google AI Studio works; `LLM_BASE_URL`/`LLM_MODEL` to use another OpenAI-compatible provider). Capped by `ASK_DAILY_LIMIT` per day and 15 per visitor; visitors can always use their own key.
   - *Summaries and "what changed"*: add the secret `NIYAM_LLM_API_KEY` to GitHub; the pipeline then summarises up to 40 documents per run, once each.
   - *Telegram alerts*: create a bot with @BotFather, then `npx wrangler secret put TELEGRAM_BOT_TOKEN`, `npx wrangler secret put TELEGRAM_WEBHOOK_SECRET` (any random string), set `TELEGRAM_BOT_USERNAME` in `wrangler.toml`, deploy, and register the webhook: `curl "https://api.telegram.org/bot<token>/setWebhook?url=<SITE_URL>/telegram/<secret>"`.
   - *Crawler contact*: set the repository variable `NIYAM_CONTACT_URL` to add a contact URL to the crawler's User-Agent.

### Free-tier limits to know

- **D1 writes**: 100,000 rows per day on the free plan. The first full load of history therefore takes several days; the pipeline exports at most `max_rows` (default 22,000) per run and continues where it stopped.
- **Workers**: 100,000 requests per day and 10 ms of CPU per request. Pages are rendered with little CPU; long documents load their text in parts.
- **D1 storage**: 5 GB. Passages are stored once, as text.

## Project layout

```
cmd/niyam/        CLI: crawl, link, reindex, export, search, stats, summarize, eval
internal/fetch    polite HTTP client (rate limit, robots.txt, conditional requests, retries)
internal/source   site adapters: rbi, sebi
internal/extract  HTML to text, PDF to text, OCR fallback
internal/enrich   reference numbers, relations, entities, topics, dates, obligations, passages
internal/store    SQLite storage, graph resolution, duplicates
internal/export   SQL export for D1 with a row budget
internal/llm      optional OpenAI-compatible client for summaries
schema/           shared SQLite/D1 schema
worker/           Cloudflare Worker: site, API, Ask, MCP, feeds, alerts
eval/             golden questions for measuring search quality
testdata/         saved pages used by the adapter tests
```

## Measuring search quality

`eval/golden.jsonl` holds questions people would ask and the documents that must come back. Run `./bin/niyam eval --api http://localhost:8787 -v` before and after any ranking change; it prints recall@5, recall@10 and MRR.

## Contributing

Adapters for more regulators are the most useful contribution: implement `source.Source`, save a few real pages under `testdata/`, and test the parser against them. Please keep crawling polite (one request per second per host, honour robots.txt, never bypass blocks).

## Licence

MIT. Documents belong to their issuing regulators; Niyam links to and reproduces public documents for reference.
