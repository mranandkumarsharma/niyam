import { describe, expect, it } from "vitest";
import { app } from "../src/index";
import { handleMcp } from "../src/mcp";
import { foldLine, icsCalendar } from "../src/feeds";
import { matchSubscription, createSubscription } from "../src/alerts";
import { testEnv } from "./helpers";

const env = testEnv();
const get = (path: string) => app.request(path, {}, env);

describe("pages", () => {
  it("renders the home page", async () => {
    const res = await get("/");
    expect(res.status).toBe(200);
    const body = await res.text();
    expect(body).toContain("Every RBI and SEBI rule");
    expect(body).toContain("Reserve Bank of India (Digital Lending) Directions, 2025");
    expect(body).toContain("Total expense ratio"); // upcoming event
  });

  it("renders search results with escaped, marked snippets", async () => {
    const res = await get("/search?q=default+loss+guarantee");
    const body = await res.text();
    expect(res.status).toBe(200);
    expect(body).toContain("<mark>");
    expect(body).toContain("/d/rbi-200/");
  });

  it("escapes user input", async () => {
    const body = await (await get("/search?q=%3Cscript%3Ealert(1)%3C%2Fscript%3E")).text();
    expect(body).not.toContain("<script>alert(1)</script>");
    expect(body).toContain("&lt;script&gt;");
  });

  it("redirects a single exact reference to its document", async () => {
    const res = await get("/search?q=RBI%2FDOR%2F2025-26%2F12");
    expect(res.status).toBe(302);
    expect(res.headers.get("location")).toMatch(/^\/d\/rbi-200\//);
  });

  it("renders a document with amendments and canonicalises the slug", async () => {
    const wrong = await get("/d/rbi-100/wrong-slug");
    expect(wrong.status).toBe(301);
    const res = await get(wrong.headers.get("location")!);
    const body = await res.text();
    expect(body).toContain("Superseded.");
    expect(body).toContain("Superseded by");
    expect(body).toContain('id="p-0"');
    expect(body).toContain('"@type":"Legislation"');
  });

  it("serves obligations as CSV and dates as iCalendar", async () => {
    const csv = await (await get("/d/sebi-300/obligations.csv")).text();
    expect(csv).toContain("AMCs shall disclose the TER daily.");
    const ics = await (await get("/deadlines.ics?entity=mutual_fund")).text();
    expect(ics).toContain("BEGIN:VEVENT");
    expect(ics).toContain("DTSTART;VALUE=DATE:20990401");
  });

  it("serves feeds, sitemaps and robots", async () => {
    expect(await (await get("/feed.xml?q=lending")).text()).toContain("<entry>");
    expect(await (await get("/sitemap.xml")).text()).toContain("/sitemap/0.xml");
    expect(await (await get("/sitemap/0.xml")).text()).toContain("/d/rbi-200/");
    expect(await (await get("/robots.txt")).text()).toContain("Sitemap: https://niyam.test/sitemap.xml");
  });

  it("returns 404 pages and JSON", async () => {
    expect((await get("/d/nope/x")).status).toBe(404);
    expect((await get("/api/documents/nope")).status).toBe(404);
  });
});

describe("api", () => {
  it("searches", async () => {
    const j = (await (await get("/api/search?q=know+your+customer")).json()) as { results: { id: string }[] };
    expect(j.results[0].id).toBe("rbi-400");
  });

  it("returns a document with relations", async () => {
    const j = (await (await get("/api/documents/rbi-200")).json()) as { amends: { relation: string; id: string }[] };
    expect(j.amends[0]).toMatchObject({ relation: "supersedes", id: "rbi-100" });
  });

  it("answers extractively without any key", async () => {
    const res = await app.request("/api/ask", { method: "POST", body: JSON.stringify({ q: "total expense ratio disclosure" }), headers: { "content-type": "application/json" } }, env);
    const j = (await res.json()) as { mode: string; sources: { url: string }[] };
    expect(j.mode).toBe("extractive");
    expect(j.sources[0].url).toMatch(/^https:\/\/niyam\.test\/d\/sebi-300\/.*#p-\d+$/);
  });

  it("validates webhook subscriptions", async () => {
    const bad = await app.request("/api/subscriptions", { method: "POST", body: JSON.stringify({ url: "http://x", query: "a" }) }, env);
    expect(bad.status).toBe(400);
    const ok = await app.request("/api/subscriptions", { method: "POST", body: JSON.stringify({ url: "https://hooks.example.com/x", query: "lending" }) }, env);
    expect(ok.status).toBe(201);
  });
});

describe("mcp", () => {
  it("initializes, lists tools and calls them", async () => {
    const init = (await handleMcp(env.DB, "https://niyam.test", { jsonrpc: "2.0", id: 1, method: "initialize", params: {} })) as { result: { serverInfo: { name: string } } };
    expect(init.result.serverInfo.name).toBe("niyam");
    expect(await handleMcp(env.DB, "https://niyam.test", { jsonrpc: "2.0", method: "notifications/initialized" })).toBeNull();
    const list = (await handleMcp(env.DB, "https://niyam.test", { jsonrpc: "2.0", id: 2, method: "tools/list" })) as { result: { tools: { name: string }[] } };
    expect(list.result.tools.map((t) => t.name)).toContain("search_regulations");
    const call = (await handleMcp(env.DB, "https://niyam.test", {
      jsonrpc: "2.0",
      id: 3,
      method: "tools/call",
      params: { name: "get_amendments", arguments: { id: "rbi-100" } },
    })) as { result: { structuredContent: { by_later_documents: { relation: string }[] } } };
    expect(call.result.structuredContent.by_later_documents[0].relation).toBe("supersedes");
    const bad = (await handleMcp(env.DB, "https://niyam.test", { jsonrpc: "2.0", id: 4, method: "tools/call", params: { name: "nope" } })) as { result: { isError: boolean } };
    expect(bad.result.isError).toBe(true);
  });

  it("works over HTTP", async () => {
    const res = await app.request("/mcp", { method: "POST", body: JSON.stringify({ jsonrpc: "2.0", id: 1, method: "tools/call", params: { name: "search_regulations", arguments: { query: "digital lending", in_force_only: true } } }), headers: { "content-type": "application/json" } }, env);
    const j = (await res.json()) as { result: { structuredContent: { results: { id: string }[] } } };
    expect(j.result.structuredContent.results.map((r) => r.id)).toEqual(["rbi-200"]);
  });
});

describe("feeds and alerts", () => {
  it("folds long iCalendar lines at 75 octets", () => {
    const line = "DESCRIPTION:" + "नियम ".repeat(40);
    for (const part of foldLine(line).split("\r\n")) expect(new TextEncoder().encode(part).length).toBeLessThanOrEqual(75);
    const ics = icsCalendar({ name: "x", siteUrl: "https://n", events: [{ document_id: "a", kind: "deadline", on_date: "2030-01-02", text: "a, b; c", title: "T" }], stamp: "2026-01-01T00:00:00.000Z" });
    expect(ics).toContain("a\\, b\\; c");
    expect(ics).toContain("DTEND;VALUE=DATE:20300103");
  });

  it("matches subscriptions against new documents", async () => {
    const sub = await createSubscription(env.DB, { channel: "webhook", target: "https://h.example.com", query: "default loss guarantee", regulator: "rbi" });
    expect((await matchSubscription(env.DB, sub, ["rbi-100", "rbi-200", "sebi-300"])).sort()).toEqual(["rbi-100", "rbi-200"]);
  });
});
