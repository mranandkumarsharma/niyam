import { describe, expect, it } from "vitest";
import { search } from "../src/search";
import { testEnv } from "./helpers";

describe("search", () => {
  const env = testEnv();
  const ids = async (q: string, extra = {}) => (await search(env.DB, { q, ...extra })).hits.map((h) => h.doc.id);

  it("finds documents by words in their text and titles", async () => {
    const r = await search(env.DB, { q: "default loss guarantee" });
    expect(r.hits[0].doc.id).toBe("rbi-200");
    expect(r.hits[0].snippet).toContain("\u0001");
    expect(r.hits.map((h) => h.doc.id)).toContain("rbi-100");
  });

  it("matches reference numbers exactly", async () => {
    const r = await search(env.DB, { q: "RBI/DOR/2025-26/12" });
    expect(r.hits[0].doc.id).toBe("rbi-200");
    expect(r.hits[0].exact).toBe(true);
  });

  it("uses synonyms and spelling variants", async () => {
    expect(await ids("know your customer")).toContain("rbi-400");
    expect(await ids("cooperative banks digital lending")).toContain("rbi-200");
    expect(await ids("TER mutual fund")).toContain("sebi-300");
  });

  it("applies filters", async () => {
    expect(await ids("lending", { regulator: "sebi" })).toEqual([]);
    expect(await ids("digital lending", { inForce: true })).toEqual(["rbi-200"]);
    expect(await ids("", { entity: "mutual_fund" })).toEqual(["sebi-300"]);
    expect(await ids("", { from: "2024-01-01" })).toEqual(["rbi-200", "sebi-300"]);
  });

  it("relaxes to OR when AND finds too little", async () => {
    const r = await search(env.DB, { q: "expense ratio guarantee" });
    expect(r.relaxed).toBe(true);
    expect(r.hits.length).toBeGreaterThan(0);
  });

  it("browses newest first with no words", async () => {
    const r = await search(env.DB, { q: "", limit: 2 });
    expect(r.hits.map((h) => h.doc.id)).toEqual(["rbi-200", "sebi-300"]);
    expect(r.total).toBe(4);
  });
});
