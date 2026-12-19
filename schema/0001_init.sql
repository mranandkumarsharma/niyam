-- Niyam schema. Used by the Go pipeline (local SQLite) and by Cloudflare D1
-- (wrangler migrations_dir points here). Keep it valid for both: no PRAGMAs,
-- and upserts must use ON CONFLICT DO UPDATE (never INSERT OR REPLACE), so the
-- FTS triggers stay correct.

CREATE TABLE IF NOT EXISTS sources (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  url TEXT NOT NULL,
  last_crawl_at TEXT,
  last_success_at TEXT,
  last_error TEXT,
  documents INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS documents (
  id TEXT PRIMARY KEY,
  regulator TEXT NOT NULL,
  doc_type TEXT NOT NULL,
  number TEXT,
  title TEXT NOT NULL,
  slug TEXT NOT NULL,
  issued_on TEXT,
  official_url TEXT NOT NULL,
  pdf_url TEXT,
  addressees TEXT,
  entities TEXT NOT NULL DEFAULT '[]',
  topics TEXT NOT NULL DEFAULT '[]',
  status TEXT NOT NULL DEFAULT 'active',
  status_note TEXT,
  summary TEXT,
  words INTEGER NOT NULL DEFAULT 0,
  pages INTEGER,
  ocr_used INTEGER NOT NULL DEFAULT 0,
  text_hash TEXT,
  simhash TEXT,
  duplicate_of TEXT,
  first_seen_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS documents_issued ON documents(issued_on DESC);
CREATE INDEX IF NOT EXISTS documents_reg_issued ON documents(regulator, issued_on DESC);
CREATE INDEX IF NOT EXISTS documents_updated ON documents(updated_at);
CREATE INDEX IF NOT EXISTS documents_seen ON documents(first_seen_at);

CREATE VIRTUAL TABLE IF NOT EXISTS documents_fts USING fts5(
  title, number, summary,
  content='documents', content_rowid='rowid',
  tokenize='porter unicode61 remove_diacritics 2'
);
CREATE TRIGGER IF NOT EXISTS documents_ai AFTER INSERT ON documents BEGIN
  INSERT INTO documents_fts(rowid, title, number, summary) VALUES (new.rowid, new.title, new.number, new.summary);
END;
CREATE TRIGGER IF NOT EXISTS documents_ad AFTER DELETE ON documents BEGIN
  INSERT INTO documents_fts(documents_fts, rowid, title, number, summary) VALUES ('delete', old.rowid, old.title, old.number, old.summary);
END;
CREATE TRIGGER IF NOT EXISTS documents_au AFTER UPDATE OF title, number, summary ON documents BEGIN
  INSERT INTO documents_fts(documents_fts, rowid, title, number, summary) VALUES ('delete', old.rowid, old.title, old.number, old.summary);
  INSERT INTO documents_fts(rowid, title, number, summary) VALUES (new.rowid, new.title, new.number, new.summary);
END;

-- The text of each document, split into passages of a few paragraphs. Search,
-- snippets and agent citations all work at passage level.
CREATE TABLE IF NOT EXISTS passages (
  id TEXT PRIMARY KEY,
  document_id TEXT NOT NULL,
  ord INTEGER NOT NULL,
  page INTEGER,
  heading TEXT,
  text TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS passages_doc ON passages(document_id, ord);

CREATE VIRTUAL TABLE IF NOT EXISTS passages_fts USING fts5(
  text,
  content='passages', content_rowid='rowid',
  tokenize='porter unicode61 remove_diacritics 2'
);
CREATE TRIGGER IF NOT EXISTS passages_ai AFTER INSERT ON passages BEGIN
  INSERT INTO passages_fts(rowid, text) VALUES (new.rowid, new.text);
END;
CREATE TRIGGER IF NOT EXISTS passages_ad AFTER DELETE ON passages BEGIN
  INSERT INTO passages_fts(passages_fts, rowid, text) VALUES ('delete', old.rowid, old.text);
END;
CREATE TRIGGER IF NOT EXISTS passages_au AFTER UPDATE OF text ON passages BEGIN
  INSERT INTO passages_fts(passages_fts, rowid, text) VALUES ('delete', old.rowid, old.text);
  INSERT INTO passages_fts(rowid, text) VALUES (new.rowid, new.text);
END;

-- Normalised reference numbers a document is known by ("RBI/2026-27/338").
CREATE TABLE IF NOT EXISTS refs (
  ref TEXT NOT NULL,
  document_id TEXT NOT NULL,
  PRIMARY KEY (ref, document_id)
);
CREATE INDEX IF NOT EXISTS refs_doc ON refs(document_id);

-- The amendment graph. target is a normalised reference number or a source
-- key such as "rbi:13205"; to_id is filled in once the target is in the corpus.
CREATE TABLE IF NOT EXISTS edges (
  from_id TEXT NOT NULL,
  target TEXT NOT NULL,
  relation TEXT NOT NULL,
  to_id TEXT,
  target_label TEXT,
  evidence TEXT,
  PRIMARY KEY (from_id, target, relation)
);
CREATE INDEX IF NOT EXISTS edges_to ON edges(to_id);

-- Dates found in the text: when something takes effect, or must be done by.
CREATE TABLE IF NOT EXISTS events (
  document_id TEXT NOT NULL,
  ord INTEGER NOT NULL,
  kind TEXT NOT NULL,
  on_date TEXT NOT NULL,
  text TEXT NOT NULL,
  PRIMARY KEY (document_id, ord)
);
CREATE INDEX IF NOT EXISTS events_date ON events(on_date);

-- Sentences that place a duty on the regulated entities.
CREATE TABLE IF NOT EXISTS obligations (
  document_id TEXT NOT NULL,
  ord INTEGER NOT NULL,
  text TEXT NOT NULL,
  due_on TEXT,
  PRIMARY KEY (document_id, ord)
);

-- Generated text (plain-language summary, what changed), cached forever.
CREATE TABLE IF NOT EXISTS summaries (
  document_id TEXT NOT NULL,
  kind TEXT NOT NULL,
  text TEXT NOT NULL,
  model TEXT,
  created_at TEXT NOT NULL,
  PRIMARY KEY (document_id, kind)
);

-- Alerts (written by the web app; read by the alerts cron).
CREATE TABLE IF NOT EXISTS subscriptions (
  id TEXT PRIMARY KEY,
  channel TEXT NOT NULL,
  target TEXT NOT NULL,
  secret TEXT,
  query TEXT NOT NULL,
  regulator TEXT,
  entity TEXT,
  created_at TEXT NOT NULL,
  last_notified_at TEXT,
  active INTEGER NOT NULL DEFAULT 1
);
CREATE INDEX IF NOT EXISTS subscriptions_target ON subscriptions(channel, target);

CREATE TABLE IF NOT EXISTS meta (
  key TEXT PRIMARY KEY,
  value TEXT
);

CREATE TABLE IF NOT EXISTS usage (
  day TEXT NOT NULL,
  bucket TEXT NOT NULL,
  count INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (day, bucket)
);

-- Crawler bookkeeping (local pipeline only; empty in D1).
CREATE TABLE IF NOT EXISTS http_cache (
  url TEXT PRIMARY KEY,
  etag TEXT,
  last_modified TEXT,
  fetched_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS crawl_state (
  source_id TEXT NOT NULL,
  key TEXT NOT NULL,
  value TEXT NOT NULL,
  PRIMARY KEY (source_id, key)
);
