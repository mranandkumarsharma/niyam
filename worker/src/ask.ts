// Ask Niyam: answers a question only from retrieved passages, with citations
// that are checked against the passages before the answer is shown.
//
// 1. Retrieve: search the question (and, with a model, a few rewritten
//    keyword queries), fuse, keep the best passages, at most two per document.
// 2. In force: if a passage comes from a superseded or withdrawn document,
//    add passages from the document that replaced it.
// 3. Answer: the model sees numbered passages and must cite them as [n], or
//    reply NOT_FOUND.
// 4. Check: drop citations to passages that do not exist, flag sentences
//    whose words do not appear in the cited passage, and refuse when nothing
//    valid is cited.
// Without a model, the result is the passages themselves (extractive mode).
import type { DB } from "./env";
import { contentWords } from "./query";
import { getDocuments, type DocRow } from "./data";
import { retrievePassages } from "./search";
import { chat, type ChatMessage, type LLMConfig } from "./llm";

export interface Source {
  n: number;
  documentId: string;
  ord: number;
  title: string;
  slug: string;
  regulator: string;
  number: string | null;
  issuedOn: string | null;
  status: string;
  officialUrl: string;
  text: string;
  note?: string;
}

export interface AskResult {
  mode: "answer" | "extractive" | "not_found";
  answer: string | null;
  sources: Source[];
  cited: number[];
  warnings: string[];
  queries: string[];
  disclaimer: string;
}

export const DISCLAIMER =
  "Niyam is not legal advice. Answers come only from the official documents cited; always read the official document before acting.";

const SYSTEM = `You answer questions about Indian financial regulation (RBI, SEBI) for compliance professionals.
Rules:
- Use ONLY the numbered passages provided. Do not use outside knowledge.
- Put a citation like [2] after every sentence that states a fact, pointing to the passage that supports it. Cite several like [1][3] if needed.
- If a passage is marked SUPERSEDED or WITHDRAWN, say so and prefer the document that replaced it.
- Mention circular numbers and dates when the passages give them.
- If the passages do not answer the question, reply with exactly: NOT_FOUND
- Be concise: at most 8 sentences or a short list. No legal advice, no speculation.`;

const REWRITE = `Rewrite the user's question into 2 or 3 short keyword search queries for a full-text index of RBI and SEBI circulars.
Use the official terms regulators use (e.g. "know your customer", "non-banking financial company", "payment aggregator").
Reply as JSON: {"queries": ["...", "..."]}`;

async function rewriteQueries(llm: LLMConfig, question: string): Promise<string[]> {
  try {
    const out = await chat(llm, [{ role: "system", content: REWRITE }, { role: "user", content: question }], { maxTokens: 150, json: true });
    const parsed = JSON.parse(out.replace(/^```(?:json)?|```$/g, "").trim()) as { queries?: unknown };
    if (Array.isArray(parsed.queries)) return parsed.queries.filter((q): q is string => typeof q === "string" && q.length < 200).slice(0, 3);
  } catch {
    // Rewriting is an optimisation; the original question still runs.
  }
  return [];
}

export async function gatherSources(
  db: DB,
  queries: string[],
  opts: { regulator?: string; documentId?: string; max?: number } = {},
): Promise<Source[]> {
  const max = opts.max ?? 8;
  const fused = new Map<string, { id: string; ord: number; score: number }>();
  for (const q of queries) {
    const rows = await retrievePassages(db, q, { regulator: opts.regulator }, { limit: 12, perDoc: 2, documentId: opts.documentId });
    rows.forEach((r, i) => {
      const key = `${r.id}#${r.ord}`;
      const cur = fused.get(key) ?? { id: r.id, ord: r.ord, score: 0 };
      cur.score += 1 / (60 + i);
      fused.set(key, cur);
    });
  }
  const perDoc = new Map<string, number>();
  const picked = [...fused.values()]
    .sort((a, b) => b.score - a.score)
    .filter((p) => {
      const n = perDoc.get(p.id) ?? 0;
      if (n >= 2) return false;
      perDoc.set(p.id, n + 1);
      return true;
    })
    .slice(0, max);
  if (picked.length === 0) return [];

  const docs = await getDocuments(db, [...new Set(picked.map((p) => p.id))]);
  const sources: Source[] = [];
  for (const p of picked) {
    const d = docs.get(p.id);
    const row = await db.prepare(`SELECT text FROM passages WHERE document_id = ? AND ord = ?`).bind(p.id, p.ord).first<{ text: string }>();
    if (!d || !row) continue;
    sources.push(toSource(sources.length + 1, d, p.ord, row.text));
  }

  // Follow supersessions so the answer reflects the rule in force.
  for (const s of [...sources]) {
    if (s.status === "active" || sources.length >= max + 3) continue;
    const repl = await db
      .prepare(
        `SELECT e.from_id AS id FROM edges e JOIN documents f ON f.id = e.from_id
         WHERE e.to_id = ? AND e.relation IN ('supersedes','withdraws','amends') AND f.duplicate_of IS NULL
         ORDER BY f.issued_on DESC LIMIT 1`,
      )
      .bind(s.documentId)
      .first<{ id: string }>();
    if (!repl || sources.some((x) => x.documentId === repl.id)) continue;
    const best = await retrievePassages(db, queries[0], {}, { limit: 1, documentId: repl.id });
    const ord = best[0]?.ord ?? 0;
    const row = await db.prepare(`SELECT text FROM passages WHERE document_id = ? AND ord = ?`).bind(repl.id, ord).first<{ text: string }>();
    const rd = (await getDocuments(db, [repl.id])).get(repl.id);
    if (row && rd) {
      const src = toSource(sources.length + 1, rd, ord, row.text);
      src.note = `Replaces or amends source [${s.n}]`;
      sources.push(src);
    }
  }
  return sources;
}

function toSource(n: number, d: DocRow, ord: number, text: string): Source {
  return {
    n,
    documentId: d.id,
    ord,
    title: d.title,
    slug: d.slug,
    regulator: d.regulator,
    number: d.number,
    issuedOn: d.issued_on,
    status: d.status,
    officialUrl: d.official_url,
    text: text.length > 2400 ? text.slice(0, 2400) + "…" : text,
  };
}

function passageBlock(sources: Source[]): string {
  return sources
    .map((s) => {
      const status = s.status === "active" ? "" : ` [${s.status.toUpperCase()}]`;
      const meta = [s.regulator.toUpperCase(), s.number, s.issuedOn].filter(Boolean).join(", ");
      return `[${s.n}] ${s.title} (${meta})${status}${s.note ? ` — ${s.note}` : ""}\n${s.text}`;
    })
    .join("\n\n");
}

/** Checks the model's citations against the sources. */
export function verifyAnswer(answer: string, sources: Source[]): { answer: string; cited: number[]; warnings: string[] } {
  const valid = new Set(sources.map((s) => s.n));
  const warnings: string[] = [];
  const cited = new Set<number>();
  let cleaned = answer.replace(/\[(\d{1,2})\]/g, (m, n: string) => {
    const k = Number(n);
    if (valid.has(k)) {
      cited.add(k);
      return m;
    }
    warnings.push(`Removed a citation to [${k}], which is not one of the sources.`);
    return "";
  });
  // Sentence-level support: words of a cited sentence should appear in its sources.
  const sentences = cleaned.split(/(?<=[.!?])\s+(?=[A-Z(\-•*])/);
  let unsupported = 0;
  for (const s of sentences) {
    const refs = [...s.matchAll(/\[(\d{1,2})\]/g)].map((m) => Number(m[1]));
    if (refs.length === 0) continue;
    const words = new Set(contentWords(s.replace(/\[\d+\]/g, "")));
    if (words.size < 4) continue;
    const pool = new Set(refs.flatMap((r) => contentWords(sources.find((x) => x.n === r)?.text ?? "")));
    let hit = 0;
    for (const w of words) if (pool.has(w) || pool.has(w.replace(/s$/, ""))) hit++;
    if (hit / words.size < 0.3) unsupported++;
  }
  if (unsupported > 0) {
    warnings.push(`${unsupported} sentence(s) use wording not found in the cited passages; check them against the sources.`);
  }
  cleaned = cleaned.replace(/[ \t]+\n/g, "\n").trim();
  return { answer: cleaned, cited: [...cited].sort((a, b) => a - b), warnings };
}

export async function ask(
  db: DB,
  question: string,
  opts: { llm?: LLMConfig | null; regulator?: string; documentId?: string } = {},
): Promise<AskResult> {
  const q = question.trim().slice(0, 600);
  const queries = [q];
  if (opts.llm) queries.push(...(await rewriteQueries(opts.llm, q)));
  const sources = await gatherSources(db, queries, { regulator: opts.regulator, documentId: opts.documentId });
  const base = { sources, queries, disclaimer: DISCLAIMER };
  if (sources.length === 0) {
    return { ...base, mode: "not_found", answer: null, cited: [], warnings: [] };
  }
  if (!opts.llm) {
    return { ...base, mode: "extractive", answer: null, cited: [], warnings: [] };
  }
  const messages: ChatMessage[] = [
    { role: "system", content: SYSTEM },
    { role: "user", content: `Question: ${q}\n\nPassages:\n\n${passageBlock(sources)}` },
  ];
  const raw = await chat(opts.llm, messages, { maxTokens: 900 });
  if (/^\s*NOT_FOUND\b/.test(raw)) {
    return { ...base, mode: "not_found", answer: null, cited: [], warnings: [] };
  }
  const v = verifyAnswer(raw, sources);
  if (v.cited.length === 0) {
    return {
      ...base,
      mode: "not_found",
      answer: null,
      cited: [],
      warnings: ["The model's answer cited no source, so it is not shown. The passages below are the closest matches."],
    };
  }
  return { ...base, mode: "answer", answer: v.answer, cited: v.cited, warnings: v.warnings };
}
