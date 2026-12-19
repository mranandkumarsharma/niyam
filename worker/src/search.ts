// Search: keyword retrieval over passages and over titles/numbers, fused
// with reciprocal rank fusion, with permission-free filters (all data is
// public). Reference numbers are matched exactly first.
import type { DB } from "./env";
import { buildMatch, parseQuery, type ParsedQuery } from "./query";
import { DOC_COLS, filterSQL, getDocuments, latest, type DocRow, type ListFilters } from "./data";

export interface SearchParams extends ListFilters {
  q: string;
  limit?: number;
  offset?: number;
  sort?: "relevance" | "newest";
}

export interface SearchHit {
  doc: DocRow;
  /** Snippet with \u0001 … \u0002 around matched terms (escape, then mark). */
  snippet: string | null;
  passage: number | null;
  score: number;
  exact: boolean;
}

export interface SearchResult {
  query: ParsedQuery;
  hits: SearchHit[];
  total: number;
  relaxed: boolean;
  filters: ListFilters;
}

const K = 60; // RRF constant

export interface PassageHit {
  id: string;
  ord: number;
  score: number;
  snip: string;
}

/** Passage-level matches, best first (one row per passage). */
export async function passageHits(db: DB, match: string, f: ListFilters, limit = 300): Promise<PassageHit[]> {
  const w = filterSQL(f);
  const { results } = await db
    .prepare(
      `SELECT p.document_id AS id, p.ord AS ord, bm25(passages_fts) AS score,
         snippet(passages_fts, 0, char(1), char(2), '…', 28) AS snip
       FROM passages_fts JOIN passages p ON p.rowid = passages_fts.rowid JOIN documents d ON d.id = p.document_id
       WHERE passages_fts MATCH ? AND ${w.sql}
       ORDER BY score LIMIT ?`,
    )
    .bind(match, ...w.params, limit)
    .all<PassageHit>();
  return results;
}

async function titleHits(db: DB, match: string, f: ListFilters, limit = 200): Promise<{ id: string; score: number }[]> {
  const w = filterSQL(f);
  const { results } = await db
    .prepare(
      `SELECT d.id AS id, bm25(documents_fts, 10.0, 6.0, 2.0) AS score
       FROM documents_fts JOIN documents d ON d.rowid = documents_fts.rowid
       WHERE documents_fts MATCH ? AND ${w.sql}
       ORDER BY score LIMIT ?`,
    )
    .bind(match, ...w.params, limit)
    .all<{ id: string; score: number }>();
  return results;
}

async function refHits(db: DB, refs: string[], f: ListFilters): Promise<string[]> {
  if (refs.length === 0) return [];
  const w = filterSQL(f);
  const { results } = await db
    .prepare(
      `SELECT DISTINCT d.id AS id FROM refs r JOIN documents d ON d.id = r.document_id
       WHERE r.ref IN (${refs.map(() => "?").join(",")}) AND ${w.sql} ORDER BY d.issued_on DESC LIMIT 20`,
    )
    .bind(...refs, ...w.params)
    .all<{ id: string }>();
  return results.map((r) => r.id);
}

/**
 * A proximity query over the first alternative of each group: all words
 * within a few tokens of each other, in any order. Null for one-word queries.
 */
export function nearMatch(q: ParsedQuery): string | null {
  if (q.groups.length < 2 || q.groups.length > 6) return null;
  const words = q.groups.map((g) => g[0]);
  const span = 4 + words.length * 2;
  return `NEAR(${words.join(" ")}, ${span})`;
}

export async function search(db: DB, params: SearchParams): Promise<SearchResult> {
  const query = parseQuery(params.q);
  const filters: ListFilters = {
    regulator: params.regulator || query.filters.regulator,
    type: params.type || query.filters.type,
    entity: params.entity || query.filters.entity,
    topic: params.topic || query.filters.topic,
    from: params.from || query.filters.from,
    to: params.to || query.filters.to,
    inForce: params.inForce,
  };
  const limit = Math.min(Math.max(params.limit ?? 20, 1), 50);
  const offset = Math.max(params.offset ?? 0, 0);

  const exactIds = await refHits(db, query.refs, filters);
  const match = buildMatch(query, "and");

  // No words: browse the newest documents with the filters.
  if (!match) {
    if (exactIds.length) {
      const docs = await getDocuments(db, exactIds);
      const hits = exactIds.flatMap((id) => (docs.get(id) ? [{ doc: docs.get(id)!, snippet: null, passage: null, score: 1, exact: true }] : []));
      return { query, hits: hits.slice(offset, offset + limit), total: hits.length, relaxed: false, filters };
    }
    const { rows, total } = await latest(db, filters, limit, offset);
    return { query, hits: rows.map((doc) => ({ doc, snippet: null, passage: null, score: 0, exact: false })), total, relaxed: false, filters };
  }

  let relaxed = false;
  const near = nearMatch(query);
  let [pHits, tHits, nHits] = await Promise.all([
    passageHits(db, match, filters),
    titleHits(db, match, filters),
    near ? passageHits(db, near, filters, 150) : Promise.resolve([] as PassageHit[]),
  ]);
  if (pHits.length + tHits.length < 5 && query.groups.length > 1) {
    const orMatch = buildMatch(query, "or")!;
    [pHits, tHits] = await Promise.all([passageHits(db, orMatch, filters), titleHits(db, orMatch, filters)]);
    relaxed = true;
  }

  // Fuse. Passage list: rank of each document's best passage.
  const scores = new Map<string, { score: number; snippet: string | null; passage: number | null; exact: boolean }>();
  const bump = (id: string, s: number) => {
    const cur = scores.get(id) ?? { score: 0, snippet: null, passage: null, exact: false };
    cur.score += s;
    scores.set(id, cur);
    return cur;
  };
  let rank = 0;
  const seenDoc = new Set<string>();
  for (const h of pHits) {
    if (seenDoc.has(h.id)) continue;
    seenDoc.add(h.id);
    const cur = bump(h.id, 1 / (K + rank++));
    cur.snippet = h.snip;
    cur.passage = h.ord;
  }
  tHits.forEach((h, i) => bump(h.id, 1.3 / (K + i)));
  // Words close together (a phrase-like match) are the strongest text signal.
  const nearSeen = new Set<string>();
  let nRank = 0;
  for (const h of nHits) {
    if (nearSeen.has(h.id)) continue;
    nearSeen.add(h.id);
    const cur = bump(h.id, 1.5 / (K + nRank++));
    if (nRank <= 1 || !cur.snippet) {
      cur.snippet = h.snip;
      cur.passage = h.ord;
    }
  }
  exactIds.forEach((id) => {
    const cur = bump(id, 1);
    cur.exact = true;
  });

  const ranked = [...scores.entries()].sort((a, b) => b[1].score - a[1].score);
  const total = ranked.length;
  let pageIds = ranked.map(([id]) => id);
  let docs: Map<string, DocRow>;
  if (params.sort === "newest") {
    // Order the whole matching set by date: fetch dates for all ids.
    docs = await getDocuments(db, pageIds);
    pageIds = pageIds.sort((a, b) => (docs.get(b)?.issued_on ?? "").localeCompare(docs.get(a)?.issued_on ?? ""));
    pageIds = pageIds.slice(offset, offset + limit);
  } else {
    pageIds = pageIds.slice(offset, offset + limit);
    docs = await getDocuments(db, pageIds);
  }
  const hits: SearchHit[] = [];
  for (const id of pageIds) {
    const d = docs.get(id);
    const s = scores.get(id)!;
    if (d) hits.push({ doc: d, snippet: s.snippet, passage: s.passage, score: s.score, exact: s.exact });
  }
  return { query, hits, total, relaxed, filters };
}

/** Passages for an agent: best passages for a match, at most perDoc per document. */
export async function retrievePassages(
  db: DB,
  q: string,
  f: ListFilters = {},
  opts: { limit?: number; perDoc?: number; documentId?: string } = {},
): Promise<{ id: string; ord: number; score: number }[]> {
  const parsed = parseQuery(q);
  let match = buildMatch(parsed, "and");
  if (!match) return [];
  const run = async (m: string) => {
    if (opts.documentId) {
      const { results } = await db
        .prepare(
          `SELECT p.document_id AS id, p.ord AS ord, bm25(passages_fts) AS score FROM passages_fts
           JOIN passages p ON p.rowid = passages_fts.rowid WHERE passages_fts MATCH ? AND p.document_id = ? ORDER BY score LIMIT 20`,
        )
        .bind(m, opts.documentId)
        .all<{ id: string; ord: number; score: number }>();
      return results;
    }
    return passageHits(db, m, f, 120);
  };
  let rows = await run(match);
  if (rows.length < 3 && parsed.groups.length > 1) {
    match = buildMatch(parsed, "or")!;
    rows = await run(match);
  }
  const perDoc = opts.perDoc ?? 2;
  const count = new Map<string, number>();
  const out: { id: string; ord: number; score: number }[] = [];
  for (const r of rows) {
    const n = count.get(r.id) ?? 0;
    if (n >= perDoc) continue;
    count.set(r.id, n + 1);
    out.push({ id: r.id, ord: r.ord, score: r.score });
    if (out.length >= (opts.limit ?? 10)) break;
  }
  return out;
}

export { DOC_COLS };
