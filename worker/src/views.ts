// Server-rendered pages. Hono's html`` escapes every interpolated value;
// only values passed through raw() are trusted, and those are built here
// from escaped text.
import { html, raw } from "hono/html";
import { DOC_TYPES, ENTITIES, REGULATORS, REGULATOR_NAMES, TOPICS } from "./env";
import { parseList, type DocRow, type EdgeRow, type EventRow, type Passage, type Stats } from "./data";
import type { SearchResult } from "./search";
import { DISCLAIMER } from "./ask";

type H = ReturnType<typeof html>;

export function esc(s: string): string {
  return s.replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c]!);
}

/** Escapes a snippet and turns the \u0001…\u0002 markers into <mark>. */
export function markSnippet(s: string | null): H | string {
  if (!s) return "";
  return raw(esc(s).replace(/\u0001/g, "<mark>").replace(/\u0002/g, "</mark>"));
}

export function fmtDate(d: string | null | undefined): string {
  if (!d) return "";
  const t = new Date(d.length === 10 ? d + "T00:00:00Z" : d);
  if (isNaN(t.getTime())) return d;
  return t.toLocaleDateString("en-IN", { day: "numeric", month: "short", year: "numeric", timeZone: "UTC" });
}

export function docPath(d: { id: string; slug: string }): string {
  return `/d/${encodeURIComponent(d.id)}/${encodeURIComponent(d.slug)}`;
}

const RELATION_OUT: Record<string, string> = {
  supersedes: "Supersedes",
  withdraws: "Withdraws",
  amends: "Amends",
  consolidates: "Consolidates",
  refers_to: "Refers to",
};
const RELATION_IN: Record<string, string> = {
  supersedes: "Superseded by",
  withdraws: "Withdrawn by",
  amends: "Amended by",
  consolidates: "Consolidated into",
  refers_to: "Referred to by",
};

export interface PageMeta {
  title: string;
  description?: string;
  canonical?: string;
  siteUrl: string;
  noindex?: boolean;
  jsonLd?: unknown;
  q?: string;
}

export function layout(meta: PageMeta, body: H | H[]): H {
  const title = meta.title === "Niyam" ? "Niyam: search Indian regulation (RBI, SEBI)" : `${meta.title} · Niyam`;
  const desc =
    meta.description ?? "Free, open-source search over RBI and SEBI circulars, master directions and regulations, with amendment tracking, deadlines and alerts.";
  return html`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>${title}</title>
<meta name="description" content="${desc}">
${meta.canonical ? html`<link rel="canonical" href="${meta.siteUrl}${meta.canonical}">` : ""}
${meta.noindex ? html`<meta name="robots" content="noindex">` : ""}
<meta property="og:title" content="${title}">
<meta property="og:description" content="${desc}">
<meta property="og:type" content="website">
<link rel="icon" href="/favicon.svg" type="image/svg+xml">
<link rel="stylesheet" href="/style.css">
<link rel="alternate" type="application/atom+xml" title="Niyam: new documents" href="/feed.xml">
<link rel="search" type="application/opensearchdescription+xml" title="Niyam" href="/opensearch.xml">
${meta.jsonLd ? raw(`<script type="application/ld+json">${JSON.stringify(meta.jsonLd).replace(/</g, "\\u003c")}</script>`) : ""}
</head>
<body>
<a class="skip" href="#main">Skip to content</a>
<header class="top">
  <a class="brand" href="/"><span class="logo" aria-hidden="true">नि</span> Niyam</a>
  <form class="topsearch" action="/search" role="search">
    <input name="q" type="search" placeholder="Search RBI and SEBI…" value="${meta.q ?? ""}" aria-label="Search">
  </form>
  <nav>
    <a href="/deadlines">Deadlines</a>
    <a href="/ask">Ask</a>
    <a href="/alerts">Alerts</a>
    <a href="/developers">API &amp; MCP</a>
    <a href="/about">About</a>
  </nav>
</header>
<main id="main">
${body}
</main>
<footer class="foot">
  <p><strong>Not legal advice.</strong> Niyam reproduces public documents and derives summaries, dates and links automatically; mistakes happen. Always rely on the official document, which every page links to.</p>
  <p><a href="/about">About</a> · <a href="/sources">Sources and freshness</a> · <a href="/developers">API &amp; MCP</a> · <a href="/feed.xml">Atom feed</a> · Open source</p>
</footer>
<script src="/app.js" defer></script>
</body>
</html>`;
}

function badges(d: DocRow): H {
  return html`<span class="badge reg-${d.regulator}">${REGULATORS[d.regulator] ?? d.regulator.toUpperCase()}</span>
<span class="badge type">${DOC_TYPES[d.doc_type] ?? d.doc_type}</span>
${d.status !== "active" ? html`<span class="badge status-${d.status}">${d.status === "superseded" ? "Superseded" : "Withdrawn"}</span>` : ""}`;
}

function resultCard(d: DocRow, snippet: string | null, passage: number | null, exact = false): H {
  const href = docPath(d) + (passage != null ? `#p-${passage}` : "");
  return html`<article class="result${d.status !== "active" ? " inactive" : ""}">
  <div class="meta">${badges(d)} <span class="date">${fmtDate(d.issued_on)}</span>${d.number ? html` <span class="num">${d.number}</span>` : ""}${exact ? html` <span class="badge exact">Reference match</span>` : ""}</div>
  <h3><a href="${href}">${d.title}</a></h3>
  ${snippet ? html`<p class="snippet">${markSnippet(snippet)}</p>` : d.summary ? html`<p class="snippet">${d.summary}</p>` : ""}
</article>`;
}

function selectOptions(map: Record<string, string>, selected: string | undefined, all: string): H {
  return html`<option value="">${all}</option>${Object.entries(map).map(
    ([k, v]) => html`<option value="${k}"${k === selected ? raw(" selected") : ""}>${v}</option>`,
  )}`;
}

function filtersForm(action: string, q: string, f: Record<string, string | undefined>, extra?: H): H {
  return html`<form class="filters" action="${action}">
  ${action === "/search" ? html`<input type="search" name="q" value="${q}" placeholder="Words, a circular number, or a question" aria-label="Search" class="bigsearch">` : ""}
  <div class="row">
    <label>Regulator <select name="regulator">${selectOptions(REGULATORS, f.regulator, "All")}</select></label>
    <label>Type <select name="type">${selectOptions(DOC_TYPES, f.type, "All types")}</select></label>
    <label>Applies to <select name="entity">${selectOptions(ENTITIES, f.entity, "Anyone")}</select></label>
    <label>From <input type="date" name="from" value="${f.from ?? ""}"></label>
    <label>To <input type="date" name="to" value="${f.to ?? ""}"></label>
    ${extra ?? ""}
    <button type="submit">${action === "/search" ? "Search" : "Apply"}</button>
  </div>
</form>`;
}

// ---------------------------------------------------------------- pages

export function homePage(siteUrl: string, st: Stats, latestRbi: DocRow[], latestSebi: DocRow[], upcoming: EventRow[]): H {
  return layout(
    {
      title: "Niyam",
      siteUrl,
      canonical: "/",
      jsonLd: {
        "@context": "https://schema.org",
        "@type": "WebSite",
        name: "Niyam",
        url: siteUrl,
        potentialAction: { "@type": "SearchAction", target: `${siteUrl}/search?q={query}`, "query-input": "required name=query" },
      },
    },
    html`<section class="hero">
  <h1>Every RBI and SEBI rule, searchable in one place.</h1>
  <p class="lede">Circulars, master directions and regulations with links to the official documents, what amends what, effective dates and deadlines, and alerts. Free and open source.</p>
  <form action="/search" class="herosearch" role="search">
    <input name="q" type="search" autofocus placeholder="e.g. digital lending default loss guarantee, KYC video verification, RBI/2024-25/12" aria-label="Search">
    <button>Search</button>
  </form>
  <p class="examples">Try: <a href="/search?q=digital+lending">digital lending</a> · <a href="/search?q=know+your+customer+nbfc">KYC for NBFCs</a> · <a href="/search?q=cyber+security+stock+brokers">cyber security for brokers</a> · <a href="/search?q=mutual+fund+expense+ratio">MF expense ratio</a> · <a href="/ask">ask a question</a></p>
  <p class="stats">${st.documents.toLocaleString("en-IN")} documents (${Object.entries(st.byRegulator)
      .map(([r, n]) => `${REGULATORS[r] ?? r} ${n.toLocaleString("en-IN")}`)
      .join(", ")}) · ${st.edges.toLocaleString("en-IN")} amendment links${st.lastUpdate ? ` · updated ${fmtDate(st.lastUpdate)}` : ""}</p>
</section>
<div class="cols">
  <section>
    <h2>Latest from RBI <a class="more" href="/search?regulator=rbi&sort=newest">all</a></h2>
    ${latestRbi.map((d) => resultCard(d, null, null))}
  </section>
  <section>
    <h2>Latest from SEBI <a class="more" href="/search?regulator=sebi&sort=newest">all</a></h2>
    ${latestSebi.map((d) => resultCard(d, null, null))}
  </section>
</div>
<section>
  <h2>Coming into effect and due <a class="more" href="/deadlines">all dates</a></h2>
  ${upcoming.length ? eventsList(upcoming) : html`<p class="muted">No upcoming dates found yet.</p>`}
</section>`,
  );
}

export function searchPage(siteUrl: string, r: SearchResult, q: string, page: number, perPage: number, sort: string): H {
  const f = r.filters;
  const params = new URLSearchParams();
  if (q) params.set("q", q);
  for (const [k, v] of Object.entries({ regulator: f.regulator, type: f.type, entity: f.entity, from: f.from, to: f.to })) if (v) params.set(k, v);
  if (sort === "newest") params.set("sort", "newest");
  const pageUrl = (p: number) => {
    const pp = new URLSearchParams(params);
    pp.set("page", String(p));
    return `/search?${pp}`;
  };
  const sortUrl = (s: string) => {
    const pp = new URLSearchParams(params);
    if (s === "newest") pp.set("sort", "newest");
    else pp.delete("sort");
    return `/search?${pp}`;
  };
  const pages = Math.ceil(r.total / perPage);
  const feedParams = new URLSearchParams(params);
  feedParams.delete("sort");
  return layout(
    { title: q ? `“${q}”` : "Browse", siteUrl, noindex: true, q },
    html`${filtersForm("/search", q, f as Record<string, string | undefined>, html`<label class="check"><input type="checkbox" name="inforce" value="1"${r.filters.inForce ? raw(" checked") : ""}> In force only</label>`)}
<div class="resultbar">
  <p>${r.total.toLocaleString("en-IN")} ${r.total === 1 ? "document" : "documents"}${r.relaxed ? html` <span class="muted">(showing documents matching some of your words)</span>` : ""}</p>
  <p class="sort">${sort === "newest" ? html`<a href="${sortUrl("relevance")}">Most relevant</a> · <strong>Newest</strong>` : html`<strong>Most relevant</strong> · <a href="${sortUrl("newest")}">Newest</a>`}
   · <a href="/feed.xml?${feedParams}" title="Subscribe to this search in a feed reader">Feed</a>
   ${q ? html` · <a href="/ask?q=${encodeURIComponent(q)}">Ask this as a question</a>` : ""}</p>
</div>
${r.hits.length ? r.hits.map((h) => resultCard(h.doc, h.snippet, h.passage, h.exact)) : html`<p class="empty">Nothing matched. Try fewer or different words, a circular number, or remove filters.</p>`}
${pages > 1
      ? html`<nav class="pager">${page > 1 ? html`<a href="${pageUrl(page - 1)}">← Previous</a>` : ""} <span>Page ${page} of ${pages}</span> ${page < pages ? html`<a href="${pageUrl(page + 1)}">Next →</a>` : ""}</nav>`
      : ""}`,
  );
}

function relationList(rows: EdgeRow[], dir: "out" | "in"): H {
  return html`<ul class="rels">${rows.map((e) => {
    const label = (dir === "out" ? RELATION_OUT : RELATION_IN)[e.relation] ?? e.relation;
    const otherId = dir === "out" ? e.to_id : e.from_id;
    const name = e.other_title ?? e.target_label ?? e.target;
    const link = otherId && e.other_slug != null ? html`<a href="${docPath({ id: otherId, slug: e.other_slug })}">${name}</a>` : html`<span>${name}</span> <span class="muted">(not in Niyam yet)</span>`;
    return html`<li><span class="rel rel-${e.relation}">${label}</span> ${link}${e.other_issued_on ? html` <span class="date">${fmtDate(e.other_issued_on)}</span>` : ""}${e.other_status && e.other_status !== "active" ? html` <span class="badge status-${e.other_status}">${e.other_status}</span>` : ""}${e.evidence ? html`<details><summary>Why</summary><q>${e.evidence}</q></details>` : ""}</li>`;
  })}</ul>`;
}

function eventsList(events: EventRow[], withDoc = true): H {
  return html`<ul class="events">${events.map(
    (e) => html`<li><time datetime="${e.on_date}">${fmtDate(e.on_date)}</time> <span class="kind kind-${e.kind}">${e.kind === "deadline" ? "Deadline" : "Takes effect"}</span>
  ${withDoc && e.title ? html`<a href="${docPath({ id: e.document_id, slug: e.slug ?? "" })}">${e.title}</a> <span class="badge reg-${e.regulator}">${REGULATORS[e.regulator ?? ""] ?? ""}</span>` : ""}
  <p class="evtext">${e.text}</p></li>`,
  )}</ul>`;
}

export const PASSAGES_ON_PAGE = 60;

export function documentPage(
  siteUrl: string,
  d: DocRow,
  passages: Passage[],
  totalPassages: number,
  edges: { out: EdgeRow[]; in: EdgeRow[] },
  events: EventRow[],
  obligations: { ord: number; text: string; due_on: string | null }[],
  summaries: Record<string, { text: string; model: string | null }>,
): H {
  const entities = parseList(d.entities);
  const topics = parseList(d.topics);
  const strongIn = edges.in.filter((e) => e.relation !== "refers_to");
  const refsIn = edges.in.filter((e) => e.relation === "refers_to");
  const description = `${REGULATOR_NAMES[d.regulator] ?? d.regulator} ${DOC_TYPES[d.doc_type] ?? ""}${d.number ? " " + d.number : ""}${d.issued_on ? ", " + fmtDate(d.issued_on) : ""}. ${d.summary ?? ""}`.slice(0, 300);
  const replaced = edges.in.find((e) => e.relation === "supersedes" || e.relation === "withdraws");
  return layout(
    {
      title: d.title,
      description,
      siteUrl,
      canonical: docPath(d),
      jsonLd: {
        "@context": "https://schema.org",
        "@type": "Legislation",
        name: d.title,
        legislationIdentifier: d.number ?? undefined,
        legislationDate: d.issued_on ?? undefined,
        legislationPassedBy: { "@type": "Organization", name: REGULATOR_NAMES[d.regulator] ?? d.regulator },
        legislationLegalForce: d.status === "active" ? "InForce" : "NotInForce",
        url: `${siteUrl}${docPath(d)}`,
        sameAs: d.official_url,
        inLanguage: "en",
      },
    },
    html`<article class="doc">
  <div class="meta">${badges(d)} <span class="date">${fmtDate(d.issued_on)}</span>${d.number ? html` <span class="num">${d.number}</span>` : ""}</div>
  <h1>${d.title}</h1>
  ${d.status !== "active"
      ? html`<div class="banner banner-${d.status}"><strong>${d.status === "withdrawn" ? "Withdrawn." : "Superseded."}</strong> ${d.status_note ?? ""}${replaced?.other_slug != null ? html` See <a href="${docPath({ id: replaced.from_id, slug: replaced.other_slug })}">${replaced.other_title}</a>.` : ""} This document may no longer be in force.</div>`
      : ""}
  <p class="actions">
    <a class="button" href="${d.official_url}" rel="noopener" target="_blank">Official page</a>
    ${d.pdf_url ? html`<a class="button" href="${d.pdf_url}" rel="noopener" target="_blank">Official PDF</a>` : ""}
    <a class="button ghost" href="/ask?doc=${encodeURIComponent(d.id)}">Ask about this document</a>
    <button class="button ghost" data-copy="${siteUrl}${docPath(d)}">Copy link</button>
  </p>
  ${d.addressees ? html`<p class="addressees"><span class="label">Addressed to</span> ${d.addressees}</p>` : ""}
  ${entities.length || topics.length
      ? html`<p class="tags">${entities.map((e) => html`<a class="tag" href="/search?entity=${e}&sort=newest">${ENTITIES[e] ?? e}</a>`)}${topics.map((t) => html`<a class="tag topic" href="/search?q=${encodeURIComponent(TOPICS[t] ?? t)}">${TOPICS[t] ?? t}</a>`)}</p>`
      : ""}

  <section class="summary">
    <h2>Summary</h2>
    ${summaries.plain
      ? html`<div class="gen">${raw(simpleMarkdown(summaries.plain.text))}<p class="muted small">Generated from the document text${summaries.plain.model ? ` by ${summaries.plain.model}` : ""}; check against the official document.</p></div>`
      : d.summary
        ? html`<p>${d.summary}</p><p class="muted small">Opening lines of the document.</p>`
        : html`<p class="muted">No summary.</p>`}
    ${summaries.what_changed
      ? html`<h3>What changed</h3><div class="gen">${raw(simpleMarkdown(summaries.what_changed.text))}<p class="muted small">Generated by comparing this document with the one it amends; check against both.</p></div>`
      : ""}
  </section>

  ${edges.out.some((e) => e.relation !== "refers_to") || strongIn.length
      ? html`<section><h2>Amendments</h2>${strongIn.length ? relationList(strongIn, "in") : ""}${relationList(
          edges.out.filter((e) => e.relation !== "refers_to"),
          "out",
        )}</section>`
      : ""}

  ${events.length ? html`<section><h2>Dates</h2>${eventsList(events, false)}<p><a href="/deadlines.ics?doc=${encodeURIComponent(d.id)}">Add these dates to your calendar</a></p></section>` : ""}

  ${obligations.length
      ? html`<section><h2>What regulated entities must do <span class="count">${obligations.length}</span></h2>
    <ol class="obligations">${obligations.map((o) => html`<li>${o.text}${o.due_on ? html` <span class="due">by ${fmtDate(o.due_on)}</span>` : ""}</li>`)}</ol>
    <p><a href="/d/${encodeURIComponent(d.id)}/obligations.csv">Download as a checklist (CSV)</a> · <span class="muted small">Sentences found by rules that look for duties ("shall ensure", "are required to"); not a complete compliance list.</span></p></section>`
      : ""}

  <section class="fulltext">
    <h2>Text</h2>
    <p class="muted small">Extracted from the official ${d.pdf_url && d.regulator !== "rbi" ? "PDF" : "page"}${d.ocr_used ? " by OCR (scanned document; errors likely)" : ""}. Click a paragraph number to copy a link to it.</p>
    <div class="passages" data-doc="${d.id}" data-total="${totalPassages}">
      ${passages.map((p) => passageHtml(p))}
    </div>
    ${totalPassages > passages.length ? html`<p><button class="button ghost" data-more="${passages.length}">Show the rest (${totalPassages - passages.length} more sections)</button></p>` : ""}
  </section>

  ${edges.out.some((e) => e.relation === "refers_to") || refsIn.length
      ? html`<section><h2>References</h2>${relationList(edges.out.filter((e) => e.relation === "refers_to"), "out")}${relationList(refsIn, "in")}</section>`
      : ""}
</article>`,
  );
}

export function passageHtml(p: Passage): H {
  return html`<div class="passage" id="p-${p.ord}"><a class="pnum" href="#p-${p.ord}" title="Link to this section">§${p.ord + 1}</a>${p.page ? html`<span class="page">p. ${p.page}</span>` : ""}${raw(
    paragraphs(p.text),
  )}</div>`;
}

function paragraphs(text: string): string {
  return text
    .split(/\n+/)
    .map((l) => l.trim())
    .filter(Boolean)
    .map((l) => `<p>${esc(l)}</p>`)
    .join("");
}

/** Minimal, safe Markdown for generated summaries: bullets and bold only. */
export function simpleMarkdown(s: string): string {
  const lines = s.split(/\n+/).map((l) => l.trim()).filter(Boolean);
  const inline = (t: string) => esc(t).replace(/\*\*(.+?)\*\*/g, "<strong>$1</strong>");
  const out: string[] = [];
  let inList = false;
  for (const l of lines) {
    const m = l.match(/^[-*•]\s+(.*)$/);
    if (m) {
      if (!inList) out.push("<ul>");
      inList = true;
      out.push(`<li>${inline(m[1])}</li>`);
    } else {
      if (inList) out.push("</ul>");
      inList = false;
      out.push(`<p>${inline(l)}</p>`);
    }
  }
  if (inList) out.push("</ul>");
  return out.join("");
}

export function deadlinesPage(siteUrl: string, events: EventRow[], f: Record<string, string | undefined>, past: boolean): H {
  const p = new URLSearchParams();
  for (const [k, v] of Object.entries(f)) if (v) p.set(k, v);
  const byMonth = new Map<string, EventRow[]>();
  for (const e of events) {
    const m = e.on_date.slice(0, 7);
    byMonth.set(m, [...(byMonth.get(m) ?? []), e]);
  }
  return layout(
    { title: "Effective dates and deadlines", siteUrl, canonical: "/deadlines", description: "Upcoming effective dates and compliance deadlines from RBI and SEBI documents, with calendar feeds." },
    html`<h1>Effective dates and deadlines</h1>
<p class="lede">Dates found in RBI and SEBI documents: when rules take effect, and when things must be done. Found automatically from the text, so always confirm in the document.</p>
${filtersForm("/deadlines", "", f, html`<label class="check"><input type="checkbox" name="past" value="1"${past ? raw(" checked") : ""}> Past dates</label>`)}
<p class="actions"><a class="button" href="/deadlines.ics?${p}">Subscribe in your calendar (.ics)</a> <span class="muted small">Works with Google Calendar, Outlook and Apple Calendar ("add calendar from URL").</span></p>
${events.length
      ? [...byMonth.entries()].map(
          ([m, evs]) => html`<section><h2>${new Date(m + "-01T00:00:00Z").toLocaleDateString("en-IN", { month: "long", year: "numeric", timeZone: "UTC" })}</h2>${eventsList(evs)}</section>`,
        )
      : html`<p class="empty">No dates for these filters.</p>`}`,
  );
}

export function askPage(siteUrl: string, q: string, doc: DocRow | null, providers: Record<string, { label: string; model: string }>, siteKey: boolean): H {
  return layout(
    { title: "Ask Niyam", siteUrl, canonical: "/ask", description: "Ask a question about RBI and SEBI rules and get an answer that cites the official documents." },
    html`<h1>Ask Niyam</h1>
<p class="lede">Ask a question in plain words. Niyam finds the relevant passages in RBI and SEBI documents and answers <strong>only from them, with a citation for every statement</strong>. If the documents don't answer it, it says so.</p>
${doc ? html`<p class="scope">Asking about: <a href="${docPath(doc)}">${doc.title}</a> <a class="muted small" href="/ask">(ask across everything)</a></p>` : ""}
<form id="askform" class="ask">
  <textarea name="q" rows="3" required placeholder="e.g. Can an NBFC offer default loss guarantee to a fintech partner, and up to what limit?">${q}</textarea>
  ${doc ? html`<input type="hidden" name="doc" value="${doc.id}">` : ""}
  <div class="row">
    <label>Regulator <select name="regulator"><option value="">Both</option><option value="rbi">RBI</option><option value="sebi">SEBI</option></select></label>
    <button type="submit">Ask</button>
  </div>
  <details class="keys"${siteKey ? "" : raw(" open")}>
    <summary>Answering model ${siteKey ? "(optional: use your own key)" : "(add a free API key to get written answers)"}</summary>
    <p class="small">Without a key you still get the most relevant passages. With a key, a model writes an answer from those passages. Your key stays in this browser and is sent only with your question, for that one request; Niyam never stores it. Free keys: <a href="https://aistudio.google.com/apikey" target="_blank" rel="noopener">Google AI Studio (Gemini)</a>, <a href="https://console.groq.com/keys" target="_blank" rel="noopener">Groq</a>.</p>
    <div class="row">
      <label>Provider <select name="provider">${Object.entries(providers).map(([k, p]) => html`<option value="${k}">${p.label}</option>`)}<option value="custom">Other (OpenAI-compatible)</option></select></label>
      <label>API key <input name="key" type="password" autocomplete="off" placeholder="paste key"></label>
      <label>Model <input name="model" placeholder="default"></label>
      <label class="base">Base URL <input name="base" placeholder="https://…/v1 (Other only)"></label>
    </div>
  </details>
</form>
<div id="answer" aria-live="polite"></div>
<p class="muted small">${DISCLAIMER}</p>`,
  );
}

export function alertsPage(siteUrl: string, botUsername: string | null): H {
  return layout(
    { title: "Alerts", siteUrl, canonical: "/alerts", description: "Free alerts when RBI or SEBI publish something that matches what you follow: Telegram, feeds, calendar and webhooks." },
    html`<h1>Alerts</h1>
<p class="lede">Get told when a new RBI or SEBI document matches what you follow. All free.</p>
<section><h2>Telegram</h2>
${botUsername
      ? html`<p>Open <a href="https://t.me/${botUsername}" target="_blank" rel="noopener">@${botUsername}</a> and send <code>/watch digital lending</code> (any words, or <code>regulator:sebi</code> to narrow). <code>/list</code> shows your alerts; <code>/unwatch 1</code> stops one.</p>`
      : html`<p class="muted">The Telegram bot is not configured on this instance.</p>`}
</section>
<section><h2>Feed reader</h2>
<p>Every search has an Atom feed. Search, then click <em>Feed</em>, or use <code>${siteUrl}/feed.xml?q=your+words&amp;regulator=rbi</code> in any feed reader (Feedly, Inoreader, Thunderbird, Outlook).</p></section>
<section><h2>Calendar</h2>
<p>Effective dates and deadlines as a calendar you can subscribe to: <code>${siteUrl}/deadlines.ics</code>, or for one kind of entity, e.g. <code>${siteUrl}/deadlines.ics?entity=nbfc</code>.</p></section>
<section><h2>Webhooks</h2>
<p>For Slack, Teams or your own systems: create a subscription with the API and Niyam will POST matching documents to your URL, signed with HMAC-SHA256 in <code>X-Niyam-Signature</code>. See <a href="/developers#webhooks">the API docs</a>.</p></section>`,
  );
}

export function developersPage(siteUrl: string): H {
  return layout(
    { title: "API and MCP server", siteUrl, canonical: "/developers", description: "Free JSON API and Model Context Protocol server for RBI and SEBI regulation search." },
    html`<h1>API and MCP server</h1>
<p class="lede">Everything on Niyam is available as JSON, and as tools for AI agents through the Model Context Protocol. Free, no key needed for reading; please be reasonable with volume.</p>
<section id="mcp"><h2>Use Niyam from Claude, ChatGPT or your own agent (MCP)</h2>
<p>Server URL: <code>${siteUrl}/mcp</code> (streamable HTTP). Tools: <code>search_regulations</code>, <code>find_passages</code>, <code>get_document</code>, <code>get_amendments</code>, <code>list_deadlines</code>.</p>
<p>In Claude: Settings → Connectors → Add custom connector → paste the URL. In Claude Code: <code>claude mcp add --transport http niyam ${siteUrl}/mcp</code>.</p></section>
<section><h2>JSON API</h2>
<table class="api">
<tr><td><code>GET /api/search?q=&amp;regulator=&amp;type=&amp;entity=&amp;from=&amp;to=&amp;inforce=1&amp;sort=newest&amp;limit=&amp;offset=</code></td><td>Search documents</td></tr>
<tr><td><code>GET /api/documents/{id}</code></td><td>One document with dates, obligations, summaries and amendments</td></tr>
<tr><td><code>GET /api/documents/{id}/passages?from=0&amp;limit=50</code></td><td>The document's text, by passage</td></tr>
<tr><td><code>GET /api/deadlines?from=&amp;to=&amp;entity=&amp;regulator=&amp;kind=</code></td><td>Effective dates and deadlines</td></tr>
<tr><td><code>POST /api/ask</code> <code>{"q": "…", "regulator": "rbi"}</code></td><td>Cited answer; send your own model key in <code>X-LLM-Key</code> (and <code>X-LLM-Provider</code>: gemini, groq, openrouter, openai)</td></tr>
<tr><td><code>GET /api/stats</code></td><td>Corpus size and source freshness</td></tr>
<tr><td><code>GET /feed.xml?q=…</code>, <code>GET /deadlines.ics?entity=…</code></td><td>Atom feed of any search; calendar of dates</td></tr>
</table></section>
<section id="webhooks"><h2>Webhooks</h2>
<p><code>POST /api/subscriptions</code> with <code>{"url": "https://your.server/hook", "query": "digital lending", "regulator": "rbi"}</code> returns an <code>id</code> and a <code>secret</code>. When new documents match, Niyam POSTs <code>{"subscription", "query", "documents": [...]}</code> with header <code>X-Niyam-Signature: sha256=&lt;hex HMAC of the body with your secret&gt;</code>. Delete with <code>DELETE /api/subscriptions/{id}</code> and header <code>X-Niyam-Secret</code>.</p></section>
<p class="muted small">All responses carry a reminder that Niyam is not legal advice; please pass it on to your users.</p>`,
  );
}

export function aboutPage(siteUrl: string, st: Stats): H {
  return layout(
    { title: "About", siteUrl, canonical: "/about" },
    html`<h1>About Niyam</h1>
<p class="lede">Niyam (नियम, "rule") is a free, open-source search engine for Indian financial regulation. It exists because the rules are published as thousands of documents across separate websites, with weak search and no easy way to see what is still in force.</p>
<h2>What it does</h2>
<ul>
<li>Collects documents from the regulators' own websites, politely (one request per second, honouring robots.txt), and links every result to the official source.</li>
<li>Reads the text (with OCR for scanned PDFs), finds reference numbers, and builds a map of which documents amend, supersede or withdraw others.</li>
<li>Finds effective dates, deadlines and sentences that place duties on regulated entities, using transparent rules.</li>
<li>Answers questions only from cited passages, and refuses when the documents do not answer.</li>
</ul>
<h2>Coverage</h2>
<p>${st.documents.toLocaleString("en-IN")} documents today. RBI: notifications and master directions. SEBI: circulars, master circulars, regulations and other legal documents published since crawling began, plus what SEBI's listings show. More regulators (CBIC/GST, CBDT, MCA, the e-Gazette) will be added where their sites allow automated access. <a href="/sources">See freshness per source.</a></p>
<h2>Limits</h2>
<ul>
<li><strong>Not legal advice.</strong> Extraction, dates, links and summaries are automatic and can be wrong or incomplete.</li>
<li>"Superseded" is inferred from the text of later documents; a document can be partly in force.</li>
<li>Generated summaries are marked as such and come from the document text only.</li>
</ul>
<h2>Privacy</h2>
<p>No accounts, no tracking. Model keys you use on the Ask page are sent with your question for that request and never stored. Alerts store only the chat id or URL you give and your query.</p>`,
  );
}

export function sourcesPage(siteUrl: string, st: Stats): H {
  return layout(
    { title: "Sources and freshness", siteUrl, canonical: "/sources" },
    html`<h1>Sources and freshness</h1>
<table class="sources"><thead><tr><th>Source</th><th>Documents</th><th>Last checked</th><th>Last success</th><th>Status</th></tr></thead><tbody>
${st.sources.map(
  (s) => html`<tr><td><a href="${s.url}" rel="noopener" target="_blank">${s.name}</a></td><td>${s.documents.toLocaleString("en-IN")}</td><td>${fmtDate(s.last_crawl_at)}</td><td>${fmtDate(s.last_success_at)}</td><td>${s.last_error ? html`<span class="badge status-withdrawn" title="${s.last_error}">error</span>` : html`<span class="badge ok">ok</span>`}</td></tr>`,
)}
</tbody></table>
<p class="muted small">Last published to this site: ${st.lastUpdate ? fmtDate(st.lastUpdate) : "unknown"}.</p>`,
  );
}

export function notFoundPage(siteUrl: string, msg = "That page does not exist."): H {
  return layout({ title: "Not found", siteUrl, noindex: true }, html`<h1>Not found</h1><p>${msg}</p><p><a href="/">Go to search</a></p>`);
}
