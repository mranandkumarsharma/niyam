// Atom feeds (subscribe to any search in a feed reader), iCalendar feeds of
// effective dates and deadlines, and sitemaps for search engines.
import type { DocRow, EventRow } from "./data";
import { DOC_TYPES, REGULATORS } from "./env";

export function xmlEscape(s: string): string {
  return s.replace(/[<>&'"]/g, (c) => ({ "<": "&lt;", ">": "&gt;", "&": "&amp;", "'": "&apos;", '"': "&quot;" })[c]!).replace(/[\u0000-\u0008\u000b\u000c\u000e-\u001f]/g, "");
}

export function atomFeed(opts: { title: string; selfUrl: string; siteUrl: string; docs: DocRow[]; updated: string }): string {
  const entries = opts.docs
    .map((d) => {
      const url = `${opts.siteUrl}/d/${d.id}/${d.slug}`;
      const updated = (d.issued_on ? d.issued_on + "T00:00:00Z" : d.updated_at) || opts.updated;
      const label = `${REGULATORS[d.regulator] ?? d.regulator.toUpperCase()} ${DOC_TYPES[d.doc_type] ?? d.doc_type}`;
      return `  <entry>
    <id>${xmlEscape(url)}</id>
    <title>${xmlEscape(d.title)}</title>
    <link href="${xmlEscape(url)}"/>
    <link rel="related" href="${xmlEscape(d.official_url)}"/>
    <updated>${xmlEscape(updated)}</updated>
    <category term="${xmlEscape(label)}"/>
    <summary>${xmlEscape([d.number, d.status !== "active" ? d.status.toUpperCase() : "", d.summary ?? ""].filter(Boolean).join(" — "))}</summary>
  </entry>`;
    })
    .join("\n");
  return `<?xml version="1.0" encoding="utf-8"?>
<feed xmlns="http://www.w3.org/2005/Atom">
  <title>${xmlEscape(opts.title)}</title>
  <id>${xmlEscape(opts.selfUrl)}</id>
  <link rel="self" href="${xmlEscape(opts.selfUrl)}"/>
  <link href="${xmlEscape(opts.siteUrl)}"/>
  <updated>${xmlEscape(opts.updated)}</updated>
  <subtitle>Indian regulation updates from Niyam. Not legal advice.</subtitle>
${entries}
</feed>
`;
}

function icsEscape(s: string): string {
  return s.replace(/\\/g, "\\\\").replace(/;/g, "\\;").replace(/,/g, "\\,").replace(/\r?\n/g, "\\n");
}

/** Folds a content line to 75 octets as RFC 5545 requires. */
export function foldLine(line: string): string {
  const enc = new TextEncoder();
  if (enc.encode(line).length <= 75) return line;
  const out: string[] = [];
  let cur = "";
  let curLen = 0;
  for (const ch of line) {
    const n = enc.encode(ch).length;
    const limit = out.length === 0 ? 75 : 74; // continuation lines start with a space
    if (curLen + n > limit) {
      out.push(cur);
      cur = "";
      curLen = 0;
    }
    cur += ch;
    curLen += n;
  }
  out.push(cur);
  return out.join("\r\n ");
}

export function icsCalendar(opts: { name: string; siteUrl: string; events: EventRow[]; stamp: string }): string {
  const lines = [
    "BEGIN:VCALENDAR",
    "VERSION:2.0",
    "PRODID:-//Niyam//Regulatory deadlines//EN",
    "CALSCALE:GREGORIAN",
    "METHOD:PUBLISH",
    `X-WR-CALNAME:${icsEscape(opts.name)}`,
    "X-PUBLISHED-TTL:PT6H",
  ];
  const stamp = opts.stamp.replace(/[-:]/g, "").replace(/\.\d+/, "").replace(/Z?$/, "Z");
  for (const e of opts.events) {
    const day = e.on_date.replace(/-/g, "");
    const next = new Date(e.on_date + "T00:00:00Z");
    next.setUTCDate(next.getUTCDate() + 1);
    const end = next.toISOString().slice(0, 10).replace(/-/g, "");
    const kind = e.kind === "deadline" ? "Deadline" : "Takes effect";
    const reg = REGULATORS[e.regulator ?? ""] ?? (e.regulator ?? "").toUpperCase();
    const url = `${opts.siteUrl}/d/${e.document_id}/${e.slug ?? ""}`;
    lines.push(
      "BEGIN:VEVENT",
      `UID:${e.document_id}-${e.kind}-${day}@niyam`,
      `DTSTAMP:${stamp}`,
      `DTSTART;VALUE=DATE:${day}`,
      `DTEND;VALUE=DATE:${end}`,
      `SUMMARY:${icsEscape(`${kind} (${reg}): ${e.title ?? e.document_id}`)}`,
      `DESCRIPTION:${icsEscape(`${e.text}\n\n${e.number ?? ""}\n${url}\nNot legal advice: read the official document.`)}`,
      `URL:${url}`,
      "TRANSP:TRANSPARENT",
      "END:VEVENT",
    );
  }
  lines.push("END:VCALENDAR");
  return lines.map(foldLine).join("\r\n") + "\r\n";
}

export const SITEMAP_PAGE = 5000;

export function sitemapIndex(siteUrl: string, pages: number, lastmod: string): string {
  const items = [`  <sitemap><loc>${xmlEscape(siteUrl)}/sitemap-pages.xml</loc><lastmod>${lastmod}</lastmod></sitemap>`];
  for (let i = 0; i < pages; i++) items.push(`  <sitemap><loc>${xmlEscape(siteUrl)}/sitemap/${i}.xml</loc><lastmod>${lastmod}</lastmod></sitemap>`);
  return `<?xml version="1.0" encoding="UTF-8"?>\n<sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">\n${items.join("\n")}\n</sitemapindex>\n`;
}

export function urlset(urls: { loc: string; lastmod?: string }[]): string {
  const items = urls.map((u) => `  <url><loc>${xmlEscape(u.loc)}</loc>${u.lastmod ? `<lastmod>${xmlEscape(u.lastmod)}</lastmod>` : ""}</url>`);
  return `<?xml version="1.0" encoding="UTF-8"?>\n<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">\n${items.join("\n")}\n</urlset>\n`;
}
