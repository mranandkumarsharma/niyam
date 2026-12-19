// Alerts on saved searches, delivered free: a Telegram bot, signed webhooks,
// and (needing nothing at all) Atom feeds of any search.
//
// The cron run looks at documents first seen since its last run, matches
// each active subscription's query against just those documents, and sends
// one message per subscription.
import type { DB, Env } from "./env";
import { buildMatch, parseQuery } from "./query";
import { filterSQL, latest, type DocRow, DOC_COLS } from "./data";
import { search } from "./search";

export interface Subscription {
  id: string;
  channel: "telegram" | "webhook";
  target: string;
  secret: string | null;
  query: string;
  regulator: string | null;
  entity: string | null;
  created_at: string;
  last_notified_at: string | null;
  active: number;
}

function randomId(bytes = 9): string {
  const b = new Uint8Array(bytes);
  crypto.getRandomValues(b);
  return [...b].map((x) => x.toString(16).padStart(2, "0")).join("");
}

export async function createSubscription(
  db: DB,
  s: { channel: Subscription["channel"]; target: string; query: string; regulator?: string; entity?: string },
): Promise<Subscription> {
  const sub: Subscription = {
    id: randomId(),
    channel: s.channel,
    target: s.target,
    secret: s.channel === "webhook" ? randomId(24) : null,
    query: s.query.slice(0, 300),
    regulator: s.regulator ?? null,
    entity: s.entity ?? null,
    created_at: new Date().toISOString(),
    last_notified_at: null,
    active: 1,
  };
  await db
    .prepare(
      `INSERT INTO subscriptions(id, channel, target, secret, query, regulator, entity, created_at, active) VALUES (?,?,?,?,?,?,?,?,1)`,
    )
    .bind(sub.id, sub.channel, sub.target, sub.secret, sub.query, sub.regulator, sub.entity, sub.created_at)
    .run();
  return sub;
}

/** Counts an action against a daily per-key limit. Returns false when over. */
export async function takeQuota(db: DB, bucket: string, limit: number): Promise<boolean> {
  const day = new Date().toISOString().slice(0, 10);
  await db
    .prepare(`INSERT INTO usage(day, bucket, count) VALUES (?, ?, 1) ON CONFLICT(day, bucket) DO UPDATE SET count = count + 1`)
    .bind(day, bucket)
    .run();
  const r = await db.prepare(`SELECT count FROM usage WHERE day = ? AND bucket = ?`).bind(day, bucket).first<{ count: number }>();
  return (r?.count ?? 0) <= limit;
}

/** Ids among `ids` that match the subscription. */
export async function matchSubscription(db: DB, sub: Subscription, ids: string[]): Promise<string[]> {
  if (ids.length === 0) return [];
  const q = parseQuery(sub.query);
  const match = buildMatch(q, "and");
  const w = filterSQL({ regulator: sub.regulator ?? undefined, entity: sub.entity ?? undefined });
  const inList = ids.map(() => "?").join(",");
  if (!match) {
    const { results } = await db
      .prepare(`SELECT d.id FROM documents d WHERE d.id IN (${inList}) AND ${w.sql}`)
      .bind(...ids, ...w.params)
      .all<{ id: string }>();
    return results.map((r) => r.id);
  }
  const [p, t] = await Promise.all([
    db
      .prepare(
        `SELECT DISTINCT p.document_id AS id FROM passages_fts JOIN passages p ON p.rowid = passages_fts.rowid
         JOIN documents d ON d.id = p.document_id WHERE passages_fts MATCH ? AND p.document_id IN (${inList}) AND ${w.sql}`,
      )
      .bind(match, ...ids, ...w.params)
      .all<{ id: string }>(),
    db
      .prepare(
        `SELECT d.id FROM documents_fts JOIN documents d ON d.rowid = documents_fts.rowid
         WHERE documents_fts MATCH ? AND d.id IN (${inList}) AND ${w.sql}`,
      )
      .bind(match, ...ids, ...w.params)
      .all<{ id: string }>(),
  ]);
  return [...new Set([...p.results, ...t.results].map((r) => r.id))];
}

async function hmacHex(secret: string, body: string): Promise<string> {
  const key = await crypto.subtle.importKey("raw", new TextEncoder().encode(secret), { name: "HMAC", hash: "SHA-256" }, false, ["sign"]);
  const sig = await crypto.subtle.sign("HMAC", key, new TextEncoder().encode(body));
  return [...new Uint8Array(sig)].map((x) => x.toString(16).padStart(2, "0")).join("");
}

function docLine(siteUrl: string, d: DocRow): string {
  const status = d.status !== "active" ? ` [${d.status}]` : "";
  return `• ${d.regulator.toUpperCase()} ${d.issued_on ?? ""}: ${d.title}${status}\n  ${siteUrl}/d/${d.id}/${d.slug}`;
}

export async function telegram(env: Env, method: string, payload: Record<string, unknown>): Promise<boolean> {
  if (!env.TELEGRAM_BOT_TOKEN) return false;
  const res = await fetch(`https://api.telegram.org/bot${env.TELEGRAM_BOT_TOKEN}/${method}`, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify(payload),
    signal: AbortSignal.timeout(10_000),
  });
  return res.ok;
}

async function deliver(env: Env, sub: Subscription, docs: DocRow[]): Promise<boolean> {
  const site = env.SITE_URL;
  if (sub.channel === "telegram") {
    const lines = docs.slice(0, 10).map((d) => docLine(site, d));
    const more = docs.length > 10 ? `\n…and ${docs.length - 10} more: ${site}/search?q=${encodeURIComponent(sub.query)}&sort=newest` : "";
    return telegram(env, "sendMessage", {
      chat_id: sub.target,
      text: `New for “${sub.query}”:\n\n${lines.join("\n\n")}${more}\n\nNot legal advice. /list to manage alerts.`,
      disable_web_page_preview: true,
    });
  }
  const body = JSON.stringify({
    subscription: sub.id,
    query: sub.query,
    documents: docs.map((d) => ({
      id: d.id,
      title: d.title,
      regulator: d.regulator,
      type: d.doc_type,
      number: d.number,
      issued_on: d.issued_on,
      status: d.status,
      summary: d.summary,
      url: `${site}/d/${d.id}/${d.slug}`,
      official_url: d.official_url,
    })),
  });
  const res = await fetch(sub.target, {
    method: "POST",
    headers: { "content-type": "application/json", "x-niyam-signature": `sha256=${await hmacHex(sub.secret ?? "", body)}` },
    body,
    signal: AbortSignal.timeout(10_000),
  });
  return res.ok;
}

/** The cron job: notify subscribers about documents first seen since the last run. */
export async function runAlerts(env: Env): Promise<{ newDocs: number; sent: number }> {
  const db = env.DB;
  const cursorRow = await db.prepare(`SELECT value FROM meta WHERE key = 'alerts_cursor'`).first<{ value: string }>();
  const newest = await db.prepare(`SELECT MAX(first_seen_at) AS m FROM documents`).first<{ m: string | null }>();
  if (!cursorRow) {
    // First run: start from now, so existing documents are not sent as "new".
    await db.prepare(`INSERT INTO meta(key, value) VALUES ('alerts_cursor', ?)`).bind(newest?.m ?? new Date().toISOString()).run();
    return { newDocs: 0, sent: 0 };
  }
  const { results: fresh } = await db
    .prepare(`SELECT ${DOC_COLS} FROM documents d WHERE d.first_seen_at > ? AND d.duplicate_of IS NULL ORDER BY d.first_seen_at LIMIT 200`)
    .bind(cursorRow.value)
    .all<DocRow>();
  if (fresh.length === 0) return { newDocs: 0, sent: 0 };
  const ids = fresh.map((d) => d.id);
  const byId = new Map(fresh.map((d) => [d.id, d]));
  const { results: subs } = await db.prepare(`SELECT * FROM subscriptions WHERE active = 1 LIMIT 2000`).all<Subscription>();
  let sent = 0;
  for (const sub of subs) {
    try {
      const matched = await matchSubscription(db, sub, ids);
      if (matched.length === 0) continue;
      const ok = await deliver(env, sub, matched.map((id) => byId.get(id)!).filter(Boolean));
      if (ok) {
        sent++;
        await db.prepare(`UPDATE subscriptions SET last_notified_at = ? WHERE id = ?`).bind(new Date().toISOString(), sub.id).run();
      }
    } catch {
      // One failing subscriber must not block the others.
    }
  }
  const last = fresh[fresh.length - 1].first_seen_at;
  await db.prepare(`UPDATE meta SET value = ? WHERE key = 'alerts_cursor'`).bind(last).run();
  return { newDocs: fresh.length, sent };
}

// ---------------------------------------------------------------- Telegram bot

const HELP = `Niyam alerts for Indian regulation (RBI, SEBI).

/watch <words>  get a message when a new circular matches, e.g.
   /watch digital lending
   /watch regulator:sebi mutual fund expense ratio
/list            your alerts
/unwatch <n>     stop alert number n
/latest          the five newest documents
Anything else is searched.

Not legal advice. Always read the official document.`;

interface TgUpdate {
  message?: { chat: { id: number }; text?: string };
}

export async function handleTelegram(env: Env, update: TgUpdate): Promise<void> {
  const msg = update.message;
  if (!msg?.text) return;
  const chat = String(msg.chat.id);
  const text = msg.text.trim();
  const reply = (t: string) => telegram(env, "sendMessage", { chat_id: chat, text: t.slice(0, 4000), disable_web_page_preview: true });
  const [cmd, ...rest] = text.split(/\s+/);
  const arg = rest.join(" ").trim();
  const db = env.DB;
  switch (cmd.toLowerCase().replace(/@.*$/, "")) {
    case "/start":
    case "/help":
      await reply(HELP);
      return;
    case "/watch": {
      if (!arg) return void (await reply("Tell me what to watch, e.g. /watch KYC for NBFCs"));
      const { results } = await db.prepare(`SELECT COUNT(*) AS n FROM subscriptions WHERE channel = 'telegram' AND target = ? AND active = 1`).bind(chat).all<{ n: number }>();
      if ((results[0]?.n ?? 0) >= 20) return void (await reply("You already have 20 alerts. /unwatch one first."));
      await createSubscription(db, { channel: "telegram", target: chat, query: arg });
      await reply(`Watching “${arg}”. I'll message you when a new RBI or SEBI document matches.`);
      return;
    }
    case "/list": {
      const { results } = await db
        .prepare(`SELECT id, query FROM subscriptions WHERE channel = 'telegram' AND target = ? AND active = 1 ORDER BY created_at`)
        .bind(chat)
        .all<{ id: string; query: string }>();
      await reply(results.length ? results.map((r, i) => `${i + 1}. ${r.query}`).join("\n") + "\n\n/unwatch <n> to stop one." : "No alerts yet. Try /watch digital lending");
      return;
    }
    case "/unwatch": {
      const n = Number(arg);
      const { results } = await db
        .prepare(`SELECT id, query FROM subscriptions WHERE channel = 'telegram' AND target = ? AND active = 1 ORDER BY created_at`)
        .bind(chat)
        .all<{ id: string; query: string }>();
      const sub = results[n - 1];
      if (!sub) return void (await reply("Use /list to see alert numbers."));
      await db.prepare(`UPDATE subscriptions SET active = 0 WHERE id = ?`).bind(sub.id).run();
      await reply(`Stopped “${sub.query}”.`);
      return;
    }
    case "/latest": {
      const { rows } = await latest(db, {}, 5);
      await reply(rows.map((d) => docLine(env.SITE_URL, d)).join("\n\n") || "Nothing yet.");
      return;
    }
    default: {
      const r = await search(db, { q: text, limit: 5 });
      await reply(
        r.hits.length
          ? r.hits.map((h) => docLine(env.SITE_URL, h.doc)).join("\n\n") + `\n\nMore: ${env.SITE_URL}/search?q=${encodeURIComponent(text)}`
          : `Nothing found for “${text}”.`,
      );
    }
  }
}
