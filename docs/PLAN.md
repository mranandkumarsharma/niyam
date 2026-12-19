# Build plan: five projects, starting with Niyam (India regulation search + agents)

## Status (19 December 2026)

Built and tested (Go: 7 packages; Worker: 32 tests; verified end to end in Cloudflare's local runtime with real data):
- Pipeline: polite fetcher, RBI and SEBI adapters, HTML/PDF/OCR extraction, enrichment (reference numbers, amendment graph from links, numbers and titles, entities, topics, dates, obligations, summaries, passages), duplicates, D1 export with row budget and resumable cursor, optional LLM summaries and "what changed", search evaluation command.
- Website and API on one Cloudflare Worker: search with synonyms, proximity ranking and reference-number lookup; document pages with amendment graph, dates, obligations (CSV) and full text; deadlines page and calendar feeds; Atom feeds for any search; sitemaps and structured data.
- Agents and automations: Ask Niyam (cited answers, citation checking, supersession following, extractive mode without a key, bring-your-own key), MCP server with five tools, Telegram bot and signed webhooks for alerts, alerts cron.
- GitHub Actions: CI, the 6-hourly crawl-and-publish pipeline (database kept in a release), deploy.

Changed from the plan, and why:
- Sources: PIB and the Income Tax (CBDT) site answer automated requests with "Access Denied", and SEBI's history pages are browser-only, so they are not crawled; SEBI builds up from its feed and listings. CBIC, MCA and the e-Gazette are not yet probed.
- Semantic vectors: Cloudflare Vectorize's free tier holds too few vectors for passage-level search, so ranking uses keywords with synonyms and proximity, plus model-rewritten queries in Ask. Vectors can be added later for document-level similarity.
- Email alerts: free email sending to arbitrary addresses needs a third-party account; Telegram, webhooks, feeds and calendars cover alerts with no account.

Next:
1. Create the Cloudflare D1 database, set `database_id` and `SITE_URL`, deploy, add the GitHub secrets, and run the pipeline (see README, "Deploy for free").
2. Grow `eval/golden.jsonl` towards 200 real questions and tune ranking against it.
3. Probe CBIC (GST), MCA and the e-Gazette; add adapters where sites allow automated access.
4. "My Brief" (a weekly digest per described business) on top of subscriptions; an in-force consolidated view of master directions.
5. Launch: ICAI/CA communities, LinkedIn, r/IndiaTax, r/LegalAdviceIndia, Show HN.

## The five, in build order
- 1 Niyam: search engine and knowledge base for Indian regulation, with agents on top (detailed below; we start here).
- 2 SysDesign Arena: graded system design simulator in the browser (static, Cloudflare Pages).
- 3 PaisaLens: private money tracker for India; statements parsed only in the browser (PWA).
- 4 Hookline: webhook inspector and relay (Cloudflare Workers + Go CLI).
- 5 BuildLab: build Redis, Git, a database and Raft in the browser with a deterministic simulator.
- Shared rules: zero spend (GitHub Actions, Cloudflare free tiers, user-supplied LLM keys), public repos, nothing taken from DevRev code, every repo ships a demo link, an architecture doc and a launch post.

## Niyam: what it is
- One search over RBI, SEBI, CBIC/GST, CBDT/Income Tax, MCA, the e-Gazette and PIB, with every result linking to the official PDF, an amends/supersedes graph, and alerts.
- On top of that knowledge base, agents that answer questions with citations, explain what changed, extract deadlines and obligations, and brief each user on what matters to them.

## Niyam architecture (all free)
- Ingest (GitHub Actions cron, every 2–6 h): one crawler per source in Go with per-host rate limits, ETag/Last-Modified, robots.txt; new or changed PDFs only.
- Extract: PDF text via pdftotext; OCR fallback with Tesseract (English + Hindi) for scans; normalise numbering, dates, regulator, document type.
- Enrich: de-duplicate across sources (content hash + near-duplicate check); extract citations ("in partial modification of circular X") into the graph; chunk text; embed with a small open model on the Actions CPU.
- Store: PDFs and extracted text in Cloudflare R2 (10 GB free); metadata, graph edges, users, saved searches in D1; index shards in R2.
- Search: hybrid keyword (BM25) + vector with reciprocal rank fusion; static shards per regulator loaded in the browser, plus a Worker endpoint for API and agent use.
- Web app: React on Cloudflare Pages; reader view with page jumps; filters; graph view; SEO page per circular.
- Free-tier watch: keep R2 under 10 GB by storing text plus links to official PDFs for older years; cap API calls per user; verify Workers AI, Cron and D1 free limits before relying on them.

## Agents and automations on the knowledge base
- Ask Niyam (Q&A agent): answers a question by searching, opening documents, following the amends/supersedes graph to the version in force, and replying only with cited passages; says "not found" rather than guessing. Runs on the user's own Gemini/Groq key, or a small daily free quota.
- What changed (change-impact agent): when a new circular lands, compares it with what it amends, then writes a plain-language summary (who is affected, what changes, effective date, deadlines) attached to the document page and the digest.
- Deadline radar (automation): extracts effective dates and compliance deadlines into structured events; publishes subscribable calendar feeds (.ics) per regulator and per entity type (bank, NBFC, broker, MF, listed company, GST taxpayer).
- Obligation extractor: turns a circular into a checklist ("must do X by Y, applies to Z") with a link to the exact paragraph; export to CSV, Notion or Google Sheets.
- My Brief (personal watch agent): a user describes their business once ("NBFC, digital lending, Maharashtra"); the agent builds saved searches and sends a weekly email or Telegram brief of only the relevant items, with "why this matters to you".
- In-force view: for a Master Direction or Act, assembles the current consolidated text with each paragraph's source amendment, so practitioners see today's rule and its history.
- Niyam for other agents: a public API plus an MCP server (search, get document, get amendments, list deadlines) so Claude, ChatGPT and developers' own agents can use Niyam as a tool.
- Integrations: alert delivery to email, Telegram, Slack and generic webhooks (later through Hookline).
- Quality guardrails: every agent answer carries citations that are checked against the retrieved text; a golden set of 200 real questions with expected circulars measures retrieval and answer accuracy on each change; a "not legal advice" notice on every answer.
- Cost control: ingestion-time LLM work (summaries, obligations, deadlines) runs once per document in GitHub Actions within free-tier rate limits and is cached forever; user-time chat uses the user's key; no always-on servers.

## Niyam milestones
- Week 1: repo, data model, crawlers for RBI and SEBI, PDF + OCR pipeline, R2/D1 storage, basic keyword search page.
- Week 2: CBIC/GST, CBDT, MCA crawlers; de-duplication; hybrid search with embeddings; reader view; SEO pages.
- Week 3: citation extraction and amends/supersedes graph; graph view; saved searches; email + Telegram alerts.
- Week 4: Ask Niyam with citations; golden question set and evaluation report.
- Week 5: What changed, Deadline radar (.ics feeds), Obligation extractor.
- Week 6: My Brief, in-force consolidated view, public API + MCP server; launch (ICAI and CA communities, LinkedIn, r/IndiaTax, r/LegalAdviceIndia, Show HN).

## Risks and how we handle them
- Source sites change layout or block crawling: one adapter per source with tests on saved HTML; polite schedules; a health dashboard showing last successful crawl per source.
- OCR errors on old scans: confidence scores, "view original PDF" always one click away, and flags users can raise on bad text.
- Wrong answers from agents: citation-checked answers only, refusal when the sources don't support an answer, visible "not legal advice".
- Free-tier limits: per-user quotas, static-first search, cached LLM outputs; never add a card.

## After Niyam
- SysDesign Arena next (2–6 weeks), then PaisaLens, Hookline and BuildLab, each with its own detailed plan before work starts.
