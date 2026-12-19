# Niyam architecture

How the system is built, and why. Scope and milestones: [PLAN.md](PLAN.md).

## Shape

Two programs share one schema:

1. **The pipeline** (Go, `cmd/niyam`) runs in scheduled GitHub Actions. It crawls, extracts, enriches and stores documents in SQLite, then exports changes as SQL for Cloudflare D1. Its SQLite file is kept between runs as an asset of a GitHub release.
2. **The Worker** (TypeScript, `worker/`) serves everything people and agents use: pages, JSON API, Ask Niyam, the MCP server, feeds, sitemaps, and an alerts cron. It only reads documents; it writes only subscriptions, usage counters and alert bookkeeping.

There is no always-on server. Heavy work (network, PDFs, OCR, LLM summaries) happens in Actions; the request path is a Worker reading D1.

## Data model (`schema/0001_init.sql`)

| Table | Holds |
|---|---|
| `documents` | One row per document: regulator, type, number, title, slug, issue date, official and PDF URLs, addressees, entity and topic tags (JSON), status (`active`, `superseded`, `withdrawn`), extractive summary, word/page counts, OCR flag, text hash, simhash, `duplicate_of`, timestamps |
| `passages` | The text, split into passages of about 1,800 characters along paragraph boundaries, with page numbers |
| `documents_fts`, `passages_fts` | FTS5 indexes (porter stemming, unicode61) kept in sync by triggers |
| `refs` | Normalised reference numbers each document is known by |
| `edges` | The amendment graph: `from_id`, `target` (a reference number or a source key like `rbi:13205`), `relation`, resolved `to_id`, label, evidence sentence |
| `events` | Effective dates and deadlines with the sentence they came from |
| `obligations` | Sentences that place duties on regulated entities, with a due date when one is stated |
| `summaries` | Cached LLM output (`plain`, `what_changed`) |
| `subscriptions`, `meta`, `usage` | Alerts, cursors and daily quotas (Worker) |
| `http_cache`, `crawl_state` | Crawler bookkeeping (pipeline only) |

## Pipeline

```mermaid
flowchart LR
  S[source adapter] -->|emit document| P[prepare + enrich]
  P --> SV[store.Save<br/>skip if unchanged]
  SV --> L[store.Link<br/>resolve edges, amendment titles,<br/>supersession, duplicates]
  L --> X[export<br/>changed rows, row budget,<br/>resumable cursor]
```

- **Fetching** (`internal/fetch`): one request at a time per host with a minimum gap (default 1 s), robots.txt per RFC 9309 (4xx means no rules; 5xx or network failure means stay away this run), ETag/Last-Modified revalidation stored in SQLite, retries with exponential backoff and Retry-After on 429/5xx, size limits. The User-Agent names the project without personal details.
- **RBI** (`internal/source/rbi`): notification pages are numbered (`NotificationUser.aspx?Id=N`) and carry the text as HTML. Each run fetches ids above the highest seen (from the RSS feed), walks back `--backfill` older ids, fetches any master direction not yet stored, and re-checks `--refresh` master directions, which RBI updates in place. A master direction shares its id with the notification that issued it, so ids are stable (`rbi-<id>`). Withdrawn banners and hyperlinks to other notifications are captured.
- **SEBI** (`internal/source/sebi`): the RSS feed and the first page of each legal listing give new documents; each detail page links a PDF, which is read with `pdftotext` and OCR when it is a scan. SEBI's older pages need an AJAX endpoint that its firewall reserves for browsers, so Niyam does not use it.
- **Enrichment** (`internal/enrich`) is rule-based and tested: reference-number patterns for RBI and SEBI; relations read from the clause governing each link or reference (amend/consolidate verbs before it, "stands withdrawn/superseded" after it, "as amended from time to time" ignored); amendments matched by title ("X Amendment Directions, 2026" amends the latest earlier "X Directions"); entity and topic tags; effective dates and deadlines from trigger phrases near dates; duty sentences; an extractive summary; passages; SHA-256 and simhash.
- **Linking** (`store.Link`) resolves edge targets to documents, marks documents superseded or withdrawn by later ones, adds title-matched amendments, and flags exact and near duplicates (simhash, banded so it scales).
- **Export** writes `INSERT … ON CONFLICT DO UPDATE` and delete-then-insert for child rows, one statement each (D1 limits statements to 100 KB), stops between documents at a row budget, and returns an `updated_at|id` cursor so the next run resumes exactly. The cursor only advances after D1 accepts the file.

## Worker

- **Search** (`search.ts`, `query.ts`): the query parser quotes every user word (so FTS5 syntax in input cannot break queries), detects reference numbers and `field:value` filters, expands abbreviations both ways and spelling variants, and drops stopwords from questions. Three ranked lists are fused with reciprocal rank fusion: passages (all words, best passage per document), titles/numbers/summaries (weighted BM25), and a proximity list (`NEAR`); exact reference matches go first. If too little matches, it relaxes to any-word matching and says so.
- **Ask** (`ask.ts`): retrieve with the question (plus model-rewritten keyword queries when a model is available), fuse, keep at most two passages per document, follow supersession to the replacing document, ask the model to cite `[n]` or reply `NOT_FOUND`, then remove citations to non-existent passages, flag sentences whose words are not in their cited passages, and refuse if nothing valid is cited. Without a model it returns the passages. User keys are forwarded for one request and never stored.
- **MCP** (`mcp.ts`): JSON-RPC over streamable HTTP with five read-only tools; every result carries official URLs and the not-legal-advice notice.
- **Pages** (`views.ts`): server-rendered with Hono's escaping `html` template; JSON-LD `Legislation` markup, canonical URLs and sitemaps for search engines; long documents render the first 60 passages and load the rest on demand.
- **Alerts** (`alerts.ts`): every 30 minutes, documents first seen since the last run are matched against each subscription's query (FTS restricted to those ids) and sent by Telegram or signed webhook. Feeds and calendars need no state at all.

## Decisions

- **No always-on servers**, so the project costs nothing and has nothing to keep alive.
- **Idempotent everything.** Documents are keyed by source ids; saves skip unchanged text; exports resume by cursor; alerts by cursor.
- **Official source first.** Every page links the official URL; Niyam stores text, not PDFs.
- **Citations or nothing** for generated answers; extractive mode always works.
- **Rules before models.** Structure comes from transparent rules anyone can test; models only add summaries on top, cached once per document.
- **Polite crawling, never bypass blocks.** Sources that refuse automated access are left out.
