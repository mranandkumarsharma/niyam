import { afterEach, describe, expect, it, vi } from "vitest";
import { createSubscription, runAlerts } from "../src/alerts";
import { testEnv } from "./helpers";

describe("alerts cron", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("starts from now, then delivers new matching documents once, signed", async () => {
    const env = testEnv();
    const sent: { url: string; body: string; sig: string | null }[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string, init: RequestInit) => {
        sent.push({ url, body: String(init.body), sig: new Headers(init.headers).get("x-niyam-signature") });
        return new Response("ok");
      }),
    );
    const sub = await createSubscription(env.DB, { channel: "webhook", target: "https://hooks.example.com/n", query: "gold receipts" });
    const nomatch = await createSubscription(env.DB, { channel: "webhook", target: "https://hooks.example.com/other", query: "insider trading" });

    // First run only records where to start.
    expect(await runAlerts(env)).toEqual({ newDocs: 0, sent: 0 });

    // A new document arrives.
    env.DB.raw
      .prepare(
        `INSERT INTO documents(id, regulator, doc_type, title, slug, issued_on, official_url, entities, topics, status, words, first_seen_at, updated_at)
         VALUES ('sebi-900','sebi','circular','Framework for Electronic Gold Receipts','framework-for-electronic-gold-receipts','2026-12-16','https://x','[]','[]','active',40,'2026-12-19T00:00:00Z','2026-12-19T00:00:00Z')`,
      )
      .run();
    env.DB.raw.prepare(`INSERT INTO passages(id, document_id, ord, text) VALUES ('sebi-900#0','sebi-900',0,'Vaults shall issue electronic gold receipts.')`).run();

    const r = await runAlerts(env);
    expect(r).toEqual({ newDocs: 1, sent: 1 });
    expect(sent).toHaveLength(1);
    expect(sent[0].url).toBe("https://hooks.example.com/n");
    expect(JSON.parse(sent[0].body).documents[0].id).toBe("sebi-900");
    expect(sent[0].sig).toMatch(/^sha256=[0-9a-f]{64}$/);
    expect(nomatch.id).not.toBe(sub.id);

    // Nothing new: nothing sent again.
    expect(await runAlerts(env)).toEqual({ newDocs: 0, sent: 0 });
    expect(sent).toHaveLength(1);
  });
});
