import { Hono, type Context } from "hono";
import { cors } from "hono/cors";
import type { Env } from "./env";
import { DOC_TYPES, ENTITIES, REGULATORS } from "./env";
import { search } from "./search";
import {
  countPassages,
  deadlines,
  getDocument,
  getEdges,
  getEvents,
  getObligations,
  getPassages,
  getSummaries,
  latest,
  parseList,
  stats,
  type DocRow,
  type ListFilters,
} from "./data";
import { ask, DISCLAIMER } from "./ask";
import { configFromHeaders, LLMError, PROVIDERS, type LLMConfig } from "./llm";
import { handleMcp } from "./mcp";
import { atomFeed, icsCalendar, sitemapIndex, SITEMAP_PAGE, urlset } from "./feeds";
import { createSubscription, handleTelegram, runAlerts, takeQuota } from "./alerts";
import * as V from "./views";

type C = Context<{ Bindings: Env }>;

const app = new Hono<{ Bindings: Env }>();

const site = (c: C) => (c.env.SITE_URL || new URL(c.req.url).origin).replace(/\/+$/, "");

function cleanFilter(v: string | undefined, allowed?: Record<string, string>): string | undefined {
  if (!v) return undefined;
  const s = v.toLowerCase().replace(/[^a-z0-9_]/g, "");
  if (!s) return undefined;
  return allowed && !allowed[s] ? undefined : s;
}

function cleanDate(v: string | undefined): string | undefined {
  return v && /^\d{4}-\d{2}-\d{2}$/.test(v) ? v : undefined;
}

function filtersFrom(c: C): ListFilters {
  return {
    regulator: cleanFilter(c.req.query("regulator"), REGULATORS),
    type: cleanFilter(c.req.query("type"), DOC_TYPES),
    entity: cleanFilter(c.req.query("entity"), ENTITIES),
    topic: cleanFilter(c.req.query("topic")),
    from: cleanDate(c.req.query("from")),
    to: cleanDate(c.req.query("to")),
    inForce: c.req.query("inforce") === "1",
  };
}

const cacheFor = (seconds: number) => ({ "cache-control": `public, max-age=${seconds}, s-maxage=${seconds * 4}` });

app.use("/api/*", cors({ origin: "*", allowHeaders: ["content-type", "x-llm-key", "x-llm-provider", "x-llm-model", "x-llm-base", "x-niyam-secret"] }));
app.use("/mcp", cors({ origin: "*", allowHeaders: ["content-type", "mcp-protocol-version", "mcp-session-id"], exposeHeaders: ["mcp-session-id"] }));

// ---------------------------------------------------------------- pages

app.get("/", async (c) => {
  const db = c.env.DB;
  const today = new Date().toISOString().slice(0, 10);
  const in60 = new Date(Date.now() + 60 * 86400_000).toISOString().slice(0, 10);
  const [st, rbi, sebi, upcoming] = await Promise.all([
    stats(db),
    latest(db, { regulator: "rbi" }, 6),
    latest(db, { regulator: "sebi" }, 6),
    deadlines(db, { fromDate: today, toDate: in60 }, 12),
  ]);
  return c.html(V.homePage(site(c), st, rbi.rows, sebi.rows, upcoming), 200, cacheFor(300));
});

app.get("/search", async (c) => {
  const q = (c.req.query("q") ?? "").trim();
  const page = Math.max(1, Math.min(50, Number(c.req.query("page")) || 1));
  const perPage = 20;
  const sort = c.req.query("sort") === "newest" ? "newest" : "relevance";
  const r = await search(c.env.DB, { q, ...filtersFrom(c), limit: perPage, offset: (page - 1) * perPage, sort });
  // A single exact reference match goes straight to the document.
  if (r.hits.length === 1 && r.hits[0].exact && page === 1 && r.query.groups.length === 0) {
    return c.redirect(V.docPath(r.hits[0].doc), 302);
  }
  return c.html(V.searchPage(site(c), r, q, page, perPage, sort));
});

app.get("/d/:id/obligations.csv", async (c) => {
  const id = c.req.param("id");
  const d = await getDocument(c.env.DB, id);
  if (!d) return c.notFound();
  const rows = await getObligations(c.env.DB, id);
  const cell = (s: string) => `"${s.replace(/"/g, '""')}"`;
  const csv = [
    ["#", "Obligation", "Due", "Document", "Number", "Issued", "Official URL", "Done", "Notes"].map(cell).join(","),
    ...rows.map((o) => [String(o.ord + 1), o.text, o.due_on ?? "", d.title, d.number ?? "", d.issued_on ?? "", d.official_url, "", ""].map(cell).join(",")),
  ].join("\r\n");
  return c.body("\ufeff" + csv, 200, {
    "content-type": "text/csv; charset=utf-8",
    "content-disposition": `attachment; filename="${d.id}-obligations.csv"`,
  });
});

app.get("/d/:id/:slug?", async (c) => {
  const db = c.env.DB;
  const id = c.req.param("id");
  const d = await getDocument(db, id);
  if (!d) return c.html(V.notFoundPage(site(c), "No document with that id."), 404);
  if (d.duplicate_of) {
    const orig = await getDocument(db, d.duplicate_of);
    if (orig) return c.redirect(V.docPath(orig), 301);
  }
  if (c.req.param("slug") !== d.slug) return c.redirect(V.docPath(d), 301);
  const [passages, total, edges, events, obligations, summaries] = await Promise.all([
    getPassages(db, id, 0, V.PASSAGES_ON_PAGE),
    countPassages(db, id),
    getEdges(db, id),
    getEvents(db, id),
    getObligations(db, id),
    getSummaries(db, id),
  ]);
  return c.html(V.documentPage(site(c), d, passages, total, edges, events, obligations, summaries), 200, cacheFor(600));
});

app.get("/deadlines", async (c) => {
  const f = filtersFrom(c);
  const past = c.req.query("past") === "1";
  const today = new Date().toISOString().slice(0, 10);
  const from = past ? new Date(Date.now() - 365 * 86400_000).toISOString().slice(0, 10) : today;
  const to = past ? today : undefined;
  const evs = await deadlines(c.env.DB, { ...f, fromDate: f.from ?? from, toDate: f.to ?? to }, 300);
  if (past) evs.reverse();
  return c.html(
    V.deadlinesPage(site(c), evs, { regulator: f.regulator, type: f.type, entity: f.entity, from: f.from, to: f.to, past: past ? "1" : undefined }, past),
    200,
    cacheFor(600),
  );
});

app.get("/deadlines.ics", async (c) => {
  const f = filtersFrom(c);
  const doc = c.req.query("doc");
  const from = new Date(Date.now() - 90 * 86400_000).toISOString().slice(0, 10);
  let evs;
  if (doc) {
    const d = await getDocument(c.env.DB, doc);
    evs = d ? (await getEvents(c.env.DB, doc)).map((e) => ({ ...e, title: d.title, slug: d.slug, regulator: d.regulator, number: d.number })) : [];
  } else {
    evs = await deadlines(c.env.DB, { ...f, fromDate: f.from ?? from, toDate: f.to }, 500);
  }
  const name = ["Niyam", f.regulator ? REGULATORS[f.regulator] : "", f.entity ? ENTITIES[f.entity] : "", "dates"].filter(Boolean).join(" ");
  return c.body(icsCalendar({ name, siteUrl: site(c), events: evs, stamp: new Date().toISOString() }), 200, {
    "content-type": "text/calendar; charset=utf-8",
    ...cacheFor(3600),
  });
});

app.get("/ask", async (c) => {
  const docId = c.req.query("doc");
  const doc = docId ? await getDocument(c.env.DB, docId) : null;
  const providers = Object.fromEntries(Object.entries(PROVIDERS).map(([k, v]) => [k, { label: v.label, model: v.model }]));
  return c.html(V.askPage(site(c), c.req.query("q") ?? "", doc, providers, !!c.env.LLM_API_KEY));
});

app.get("/alerts", async (c) => c.html(V.alertsPage(site(c), c.env.TELEGRAM_BOT_TOKEN ? c.env.TELEGRAM_BOT_USERNAME ?? null : null), 200, cacheFor(3600)));
app.get("/developers", (c) => c.html(V.developersPage(site(c)), 200, cacheFor(3600)));
app.get("/about", async (c) => c.html(V.aboutPage(site(c), await stats(c.env.DB)), 200, cacheFor(3600)));
app.get("/sources", async (c) => c.html(V.sourcesPage(site(c), await stats(c.env.DB)), 200, cacheFor(300)));

// ---------------------------------------------------------------- feeds and SEO

app.get("/feed.xml", async (c) => {
  const f = filtersFrom(c);
  const q = (c.req.query("q") ?? "").trim();
  let docs: DocRow[];
  if (q) {
    docs = (await search(c.env.DB, { q, ...f, limit: 50, sort: "newest" })).hits.map((h) => h.doc);
  } else {
    docs = (await latest(c.env.DB, f, 50)).rows;
  }
  const self = new URL(c.req.url);
  const title = ["Niyam", q ? `“${q}”` : "", f.regulator ? REGULATORS[f.regulator] : "RBI and SEBI", f.entity ? `for ${ENTITIES[f.entity]}` : ""].filter(Boolean).join(" ");
  const updated = docs[0]?.updated_at || new Date().toISOString();
  return c.body(atomFeed({ title, selfUrl: `${site(c)}/feed.xml${self.search}`, siteUrl: site(c), docs, updated }), 200, {
    "content-type": "application/atom+xml; charset=utf-8",
    ...cacheFor(900),
  });
});

app.get("/robots.txt", (c) =>
  c.text(`User-agent: *\nAllow: /\nDisallow: /search\nDisallow: /api/\nDisallow: /ask\n\nSitemap: ${site(c)}/sitemap.xml\n`, 200, cacheFor(86400)),
);

app.get("/opensearch.xml", (c) =>
  c.body(
    `<?xml version="1.0" encoding="UTF-8"?>
<OpenSearchDescription xmlns="http://a9.com/-/spec/opensearch/1.1/">
  <ShortName>Niyam</ShortName>
  <Description>Search RBI and SEBI regulation</Description>
  <Url type="text/html" template="${site(c)}/search?q={searchTerms}"/>
</OpenSearchDescription>`,
    200,
    { "content-type": "application/opensearchdescription+xml", ...cacheFor(86400) },
  ),
);

app.get("/sitemap.xml", async (c) => {
  const r = await c.env.DB.prepare(`SELECT COUNT(*) AS n FROM documents WHERE duplicate_of IS NULL`).first<{ n: number }>();
  const pages = Math.ceil((r?.n ?? 0) / SITEMAP_PAGE);
  return c.body(sitemapIndex(site(c), pages, new Date().toISOString().slice(0, 10)), 200, { "content-type": "application/xml", ...cacheFor(3600) });
});

app.get("/sitemap-pages.xml", (c) =>
  c.body(urlset(["/", "/deadlines", "/ask", "/alerts", "/developers", "/about", "/sources"].map((p) => ({ loc: site(c) + p }))), 200, {
    "content-type": "application/xml",
    ...cacheFor(86400),
  }),
);

app.get("/sitemap/:n", async (c) => {
  const n = Number(c.req.param("n").replace(/\.xml$/, ""));
  if (!Number.isInteger(n) || n < 0) return c.notFound();
  const { results } = await c.env.DB.prepare(
    `SELECT id, slug, updated_at FROM documents WHERE duplicate_of IS NULL ORDER BY rowid LIMIT ? OFFSET ?`,
  )
    .bind(SITEMAP_PAGE, n * SITEMAP_PAGE)
    .all<{ id: string; slug: string; updated_at: string }>();
  return c.body(urlset(results.map((d) => ({ loc: site(c) + V.docPath(d), lastmod: d.updated_at.slice(0, 10) }))), 200, {
    "content-type": "application/xml",
    ...cacheFor(3600),
  });
});

// ---------------------------------------------------------------- JSON API

function docJson(siteUrl: string, d: DocRow) {
  return {
    id: d.id,
    title: d.title,
    regulator: d.regulator,
    type: d.doc_type,
    number: d.number,
    issued_on: d.issued_on,
    status: d.status,
    status_note: d.status_note,
    summary: d.summary,
    addressees: d.addressees,
    entities: parseList(d.entities),
    topics: parseList(d.topics),
    official_url: d.official_url,
    pdf_url: d.pdf_url,
    url: siteUrl + V.docPath(d),
  };
}

app.get("/api/search", async (c) => {
  const limit = Math.min(50, Math.max(1, Number(c.req.query("limit")) || 20));
  const offset = Math.max(0, Number(c.req.query("offset")) || 0);
  const r = await search(c.env.DB, {
    q: c.req.query("q") ?? "",
    ...filtersFrom(c),
    limit,
    offset,
    sort: c.req.query("sort") === "newest" ? "newest" : "relevance",
  });
  return c.json({
    total: r.total,
    relaxed: r.relaxed,
    results: r.hits.map((h) => ({ ...docJson(site(c), h.doc), snippet: h.snippet?.replace(/\u0001/g, "<mark>").replace(/\u0002/g, "</mark>") ?? null, passage: h.passage, exact: h.exact })),
    disclaimer: DISCLAIMER,
  });
});

app.get("/api/documents/:id", async (c) => {
  const db = c.env.DB;
  const id = c.req.param("id");
  const d = await getDocument(db, id);
  if (!d) return c.json({ error: "not found" }, 404);
  const [edges, events, obligations, summaries, passages] = await Promise.all([getEdges(db, id), getEvents(db, id), getObligations(db, id), getSummaries(db, id), countPassages(db, id)]);
  return c.json({
    ...docJson(site(c), d),
    duplicate_of: d.duplicate_of,
    summaries,
    dates: events.map((e) => ({ kind: e.kind, date: e.on_date, text: e.text })),
    obligations,
    amends: edges.out.map((e) => ({ relation: e.relation, id: e.to_id, reference: e.target_label ?? e.target, title: e.other_title, evidence: e.evidence })),
    amended_by: edges.in.map((e) => ({ relation: e.relation, id: e.from_id, title: e.other_title, issued_on: e.other_issued_on, evidence: e.evidence })),
    passages,
    disclaimer: DISCLAIMER,
  });
});

app.get("/api/documents/:id/passages", async (c) => {
  const from = Math.max(0, Number(c.req.query("from")) || 0);
  const limit = Math.min(200, Math.max(1, Number(c.req.query("limit")) || 50));
  const rows = await getPassages(c.env.DB, c.req.param("id"), from, limit);
  if (c.req.query("format") === "html") {
    const parts = await Promise.all(rows.map((p) => V.passageHtml(p)));
    return c.html(parts.map(String).join(""));
  }
  return c.json({ passages: rows });
});

app.get("/api/deadlines", async (c) => {
  const f = filtersFrom(c);
  const today = new Date().toISOString().slice(0, 10);
  const rows = await deadlines(c.env.DB, { ...f, fromDate: f.from ?? today, toDate: f.to, kind: cleanFilter(c.req.query("kind")) }, 500);
  return c.json({ events: rows, disclaimer: DISCLAIMER });
});

app.get("/api/stats", async (c) => c.json(await stats(c.env.DB)));

app.post("/api/ask", async (c) => {
  let body: { q?: string; regulator?: string; doc?: string };
  try {
    body = await c.req.json();
  } catch {
    return c.json({ error: "send JSON: {\"q\": \"your question\"}" }, 400);
  }
  const q = (body.q ?? "").trim();
  if (q.length < 3) return c.json({ error: "question too short" }, 400);
  const ip = c.req.header("cf-connecting-ip") ?? "local";
  let llm: LLMConfig | null = configFromHeaders(c.req.raw.headers);
  let usedSiteKey = false;
  if (!llm && c.env.LLM_API_KEY) {
    const limit = Number(c.env.ASK_DAILY_LIMIT ?? "100");
    if ((await takeQuota(c.env.DB, "ask:site", limit)) && (await takeQuota(c.env.DB, `ask:ip:${ip}`, 15))) {
      llm = {
        apiKey: c.env.LLM_API_KEY,
        baseUrl: c.env.LLM_BASE_URL || PROVIDERS.gemini.baseUrl,
        model: c.env.LLM_MODEL || PROVIDERS.gemini.model,
      };
      usedSiteKey = true;
    }
  }
  try {
    const result = await ask(c.env.DB, q, {
      llm,
      regulator: cleanFilter(body.regulator, REGULATORS),
      documentId: typeof body.doc === "string" ? body.doc : undefined,
    });
    return c.json({
      ...result,
      sources: result.sources.map((s) => ({ ...s, url: `${site(c)}${V.docPath({ id: s.documentId, slug: s.slug })}#p-${s.ord}` })),
      model: llm ? (usedSiteKey ? "site" : "yours") : null,
    });
  } catch (e) {
    if (e instanceof LLMError) {
      return c.json({ error: `The model provider refused the request (${e.status}). Check your key, model and quota.` }, 502);
    }
    throw e;
  }
});

app.post("/api/subscriptions", async (c) => {
  let body: { url?: string; query?: string; regulator?: string; entity?: string };
  try {
    body = await c.req.json();
  } catch {
    return c.json({ error: "send JSON" }, 400);
  }
  const url = body.url ?? "";
  if (!/^https:\/\/[^\s/]+\.[^\s]+$/.test(url) || url.length > 500) return c.json({ error: "url must be an https URL" }, 400);
  const query = (body.query ?? "").trim();
  if (!query) return c.json({ error: "query is required" }, 400);
  const ip = c.req.header("cf-connecting-ip") ?? "local";
  if (!(await takeQuota(c.env.DB, `sub:ip:${ip}`, 20))) return c.json({ error: "too many subscriptions today" }, 429);
  const sub = await createSubscription(c.env.DB, {
    channel: "webhook",
    target: url,
    query,
    regulator: cleanFilter(body.regulator, REGULATORS),
    entity: cleanFilter(body.entity, ENTITIES),
  });
  return c.json({ id: sub.id, secret: sub.secret, query: sub.query, note: "Keep the secret: it signs deliveries and is needed to delete the subscription." }, 201);
});

app.delete("/api/subscriptions/:id", async (c) => {
  const secret = c.req.header("x-niyam-secret") ?? "";
  const r = await c.env.DB.prepare(`SELECT secret FROM subscriptions WHERE id = ?`).bind(c.req.param("id")).first<{ secret: string | null }>();
  if (!r || !secret || r.secret !== secret) return c.json({ error: "not found" }, 404);
  await c.env.DB.prepare(`UPDATE subscriptions SET active = 0 WHERE id = ?`).bind(c.req.param("id")).run();
  return c.json({ ok: true });
});

// ---------------------------------------------------------------- MCP

app.post("/mcp", async (c) => {
  let body: unknown;
  try {
    body = await c.req.json();
  } catch {
    return c.json({ jsonrpc: "2.0", id: null, error: { code: -32700, message: "parse error" } }, 400);
  }
  const out = await handleMcp(c.env.DB, site(c), body);
  if (out === null) return c.body(null, 202);
  return c.json(out);
});

app.get("/mcp", (c) =>
  c.json({ name: "niyam", transport: "streamable-http", usage: `POST JSON-RPC 2.0 to ${site(c)}/mcp`, docs: `${site(c)}/developers#mcp` }, 405, { allow: "POST" }),
);

// ---------------------------------------------------------------- Telegram

app.post("/telegram/:secret", async (c) => {
  if (!c.env.TELEGRAM_WEBHOOK_SECRET || c.req.param("secret") !== c.env.TELEGRAM_WEBHOOK_SECRET) return c.notFound();
  const update = await c.req.json().catch(() => null);
  if (update) c.executionCtx.waitUntil(handleTelegram(c.env, update));
  return c.json({ ok: true });
});

// ---------------------------------------------------------------- errors

app.notFound((c) => {
  if (c.req.path.startsWith("/api/") || c.req.path === "/mcp") return c.json({ error: "not found" }, 404);
  return c.html(V.notFoundPage(site(c)), 404);
});

app.onError((err, c) => {
  console.error(err);
  if (c.req.path.startsWith("/api/") || c.req.path === "/mcp") return c.json({ error: "internal error" }, 500);
  return c.html(V.notFoundPage(site(c), "Something went wrong on our side. Please try again."), 500);
});

export default {
  fetch: app.fetch,
  async scheduled(_event: unknown, env: Env, ctx: { waitUntil(p: Promise<unknown>): void }) {
    ctx.waitUntil(runAlerts(env).then((r) => console.log("alerts", r)));
  },
};

export { app };
