// Database reads: documents, passages, the amendment graph, deadlines,
// summaries and statistics.
import type { DB } from "./env";

export interface DocRow {
  id: string;
  regulator: string;
  doc_type: string;
  number: string | null;
  title: string;
  slug: string;
  issued_on: string | null;
  official_url: string;
  pdf_url: string | null;
  addressees: string | null;
  entities: string;
  topics: string;
  status: string;
  status_note: string | null;
  summary: string | null;
  words: number;
  pages: number | null;
  ocr_used: number;
  duplicate_of: string | null;
  first_seen_at: string;
  updated_at: string;
}

export interface Passage {
  ord: number;
  page: number | null;
  heading: string | null;
  text: string;
}

export interface EdgeRow {
  from_id: string;
  target: string;
  relation: string;
  to_id: string | null;
  target_label: string | null;
  evidence: string | null;
  other_title: string | null;
  other_slug: string | null;
  other_issued_on: string | null;
  other_regulator: string | null;
  other_status: string | null;
}

export interface EventRow {
  document_id: string;
  kind: string;
  on_date: string;
  text: string;
  title?: string;
  slug?: string;
  regulator?: string;
  number?: string | null;
}

export const DOC_COLS = `d.id, d.regulator, d.doc_type, d.number, d.title, d.slug, d.issued_on, d.official_url, d.pdf_url,
  d.addressees, d.entities, d.topics, d.status, d.status_note, d.summary, d.words, d.pages, d.ocr_used, d.duplicate_of,
  d.first_seen_at, d.updated_at`;

export function parseList(s: string | null | undefined): string[] {
  if (!s) return [];
  try {
    const v = JSON.parse(s);
    return Array.isArray(v) ? v.map(String) : [];
  } catch {
    return [];
  }
}

export async function getDocument(db: DB, id: string): Promise<DocRow | null> {
  return db.prepare(`SELECT ${DOC_COLS} FROM documents d WHERE d.id = ?`).bind(id).first<DocRow>();
}

export async function getDocuments(db: DB, ids: string[]): Promise<Map<string, DocRow>> {
  const out = new Map<string, DocRow>();
  for (let i = 0; i < ids.length; i += 50) {
    const chunk = ids.slice(i, i + 50);
    const { results } = await db
      .prepare(`SELECT ${DOC_COLS} FROM documents d WHERE d.id IN (${chunk.map(() => "?").join(",")})`)
      .bind(...chunk)
      .all<DocRow>();
    for (const r of results) out.set(r.id, r);
  }
  return out;
}

export async function getPassages(db: DB, id: string, from = 0, limit = 1000): Promise<Passage[]> {
  const { results } = await db
    .prepare(`SELECT ord, page, heading, text FROM passages WHERE document_id = ? AND ord >= ? ORDER BY ord LIMIT ?`)
    .bind(id, from, limit)
    .all<Passage>();
  return results;
}

export async function countPassages(db: DB, id: string): Promise<number> {
  const r = await db.prepare(`SELECT COUNT(*) AS n FROM passages WHERE document_id = ?`).bind(id).first<{ n: number }>();
  return r?.n ?? 0;
}

/** Outgoing edges (what this document amends or cites) and incoming ones (what amends it). */
export async function getEdges(db: DB, id: string): Promise<{ out: EdgeRow[]; in: EdgeRow[] }> {
  const outQ = db
    .prepare(
      `SELECT e.from_id, e.target, e.relation, e.to_id, e.target_label, e.evidence,
        o.title AS other_title, o.slug AS other_slug, o.issued_on AS other_issued_on, o.regulator AS other_regulator, o.status AS other_status
       FROM edges e LEFT JOIN documents o ON o.id = e.to_id WHERE e.from_id = ?
       ORDER BY CASE e.relation WHEN 'supersedes' THEN 0 WHEN 'withdraws' THEN 1 WHEN 'amends' THEN 2 WHEN 'consolidates' THEN 3 ELSE 4 END, o.issued_on DESC
       LIMIT 200`,
    )
    .bind(id)
    .all<EdgeRow>();
  const inQ = db
    .prepare(
      `SELECT e.from_id, e.target, e.relation, e.to_id, e.target_label, e.evidence,
        o.title AS other_title, o.slug AS other_slug, o.issued_on AS other_issued_on, o.regulator AS other_regulator, o.status AS other_status
       FROM edges e JOIN documents o ON o.id = e.from_id WHERE e.to_id = ? AND o.duplicate_of IS NULL
       ORDER BY CASE e.relation WHEN 'supersedes' THEN 0 WHEN 'withdraws' THEN 1 WHEN 'amends' THEN 2 WHEN 'consolidates' THEN 3 ELSE 4 END, o.issued_on DESC
       LIMIT 200`,
    )
    .bind(id)
    .all<EdgeRow>();
  const [o, i] = await Promise.all([outQ, inQ]);
  // One row per related document: keep the strongest relation.
  return { out: dedupeEdges(o.results, "to"), in: dedupeEdges(i.results, "from") };
}

function dedupeEdges(rows: EdgeRow[], side: "to" | "from"): EdgeRow[] {
  const seen = new Set<string>();
  const out: EdgeRow[] = [];
  for (const r of rows) {
    const key = side === "to" ? r.to_id ?? r.target : r.from_id;
    if (seen.has(key)) continue;
    seen.add(key);
    out.push(r);
  }
  return out;
}

export async function getEvents(db: DB, id: string): Promise<EventRow[]> {
  const { results } = await db
    .prepare(`SELECT document_id, kind, on_date, text FROM events WHERE document_id = ? ORDER BY on_date`)
    .bind(id)
    .all<EventRow>();
  return results;
}

export async function getObligations(db: DB, id: string): Promise<{ ord: number; text: string; due_on: string | null }[]> {
  const { results } = await db
    .prepare(`SELECT ord, text, due_on FROM obligations WHERE document_id = ? ORDER BY ord`)
    .bind(id)
    .all<{ ord: number; text: string; due_on: string | null }>();
  return results;
}

export async function getSummaries(db: DB, id: string): Promise<Record<string, { text: string; model: string | null }>> {
  const { results } = await db
    .prepare(`SELECT kind, text, model FROM summaries WHERE document_id = ?`)
    .bind(id)
    .all<{ kind: string; text: string; model: string | null }>();
  const out: Record<string, { text: string; model: string | null }> = {};
  for (const r of results) out[r.kind] = { text: r.text, model: r.model };
  return out;
}

export interface ListFilters {
  regulator?: string;
  type?: string;
  entity?: string;
  topic?: string;
  from?: string;
  to?: string;
  inForce?: boolean;
}

/** Escapes LIKE wildcards (with ESCAPE '\\') and drops quotes. */
function likeEscape(s: string): string {
  return s.replace(/"/g, "").replace(/[\\%_]/g, (c) => "\\" + c);
}

/** SQL conditions (on alias d) and their parameters for the filters. */
export function filterSQL(f: ListFilters): { sql: string; params: unknown[] } {
  const conds = ["d.duplicate_of IS NULL"];
  const params: unknown[] = [];
  if (f.regulator) {
    conds.push("d.regulator = ?");
    params.push(f.regulator);
  }
  if (f.type) {
    conds.push("d.doc_type = ?");
    params.push(f.type);
  }
  if (f.entity) {
    conds.push("d.entities LIKE ? ESCAPE '\\'");
    params.push(`%"${likeEscape(f.entity)}"%`);
  }
  if (f.topic) {
    conds.push("d.topics LIKE ? ESCAPE '\\'");
    params.push(`%"${likeEscape(f.topic)}"%`);
  }
  if (f.from) {
    conds.push("d.issued_on >= ?");
    params.push(f.from);
  }
  if (f.to) {
    conds.push("d.issued_on <= ?");
    params.push(f.to);
  }
  if (f.inForce) conds.push("d.status = 'active'");
  return { sql: conds.join(" AND "), params };
}

export async function latest(db: DB, f: ListFilters, limit = 20, offset = 0): Promise<{ rows: DocRow[]; total: number }> {
  const w = filterSQL(f);
  const [rows, count] = await Promise.all([
    db
      .prepare(`SELECT ${DOC_COLS} FROM documents d WHERE ${w.sql} ORDER BY d.issued_on DESC, d.id DESC LIMIT ? OFFSET ?`)
      .bind(...w.params, limit, offset)
      .all<DocRow>(),
    db.prepare(`SELECT COUNT(*) AS n FROM documents d WHERE ${w.sql}`).bind(...w.params).first<{ n: number }>(),
  ]);
  return { rows: rows.results, total: count?.n ?? 0 };
}

export async function deadlines(
  db: DB,
  f: ListFilters & { kind?: string; fromDate: string; toDate?: string },
  limit = 200,
): Promise<EventRow[]> {
  const w = filterSQL(f);
  const params: unknown[] = [f.fromDate];
  let sql = `SELECT ev.document_id, ev.kind, ev.on_date, ev.text, d.title, d.slug, d.regulator, d.number
    FROM events ev JOIN documents d ON d.id = ev.document_id WHERE ev.on_date >= ?`;
  if (f.toDate) {
    sql += " AND ev.on_date <= ?";
    params.push(f.toDate);
  }
  if (f.kind) {
    sql += " AND ev.kind = ?";
    params.push(f.kind);
  }
  sql += ` AND ${w.sql} ORDER BY ev.on_date, d.issued_on DESC LIMIT ?`;
  const { results } = await db.prepare(sql).bind(...params, ...w.params, limit).all<EventRow>();
  return results;
}

export interface Stats {
  documents: number;
  byRegulator: Record<string, number>;
  passages: number;
  edges: number;
  lastUpdate: string | null;
  sources: { id: string; name: string; url: string; last_crawl_at: string | null; last_success_at: string | null; last_error: string | null; documents: number }[];
}

export async function stats(db: DB): Promise<Stats> {
  const [byReg, p, e, meta, sources] = await Promise.all([
    db.prepare(`SELECT regulator, COUNT(*) AS n FROM documents WHERE duplicate_of IS NULL GROUP BY regulator`).all<{ regulator: string; n: number }>(),
    db.prepare(`SELECT COUNT(*) AS n FROM passages`).first<{ n: number }>(),
    db.prepare(`SELECT COUNT(*) AS n FROM edges WHERE to_id IS NOT NULL`).first<{ n: number }>(),
    db.prepare(`SELECT value FROM meta WHERE key = 'last_publish'`).first<{ value: string }>(),
    db.prepare(`SELECT id, name, url, last_crawl_at, last_success_at, last_error, documents FROM sources ORDER BY id`).all<Stats["sources"][number]>(),
  ]);
  const byRegulator: Record<string, number> = {};
  let documents = 0;
  for (const r of byReg.results) {
    byRegulator[r.regulator] = r.n;
    documents += r.n;
  }
  return { documents, byRegulator, passages: p?.n ?? 0, edges: e?.n ?? 0, lastUpdate: meta?.value ?? null, sources: sources.results };
}
