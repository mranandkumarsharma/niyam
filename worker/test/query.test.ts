import { describe, expect, it } from "vitest";
import { buildMatch, parseQuery } from "../src/query";
import { makeDB } from "./helpers";

describe("parseQuery", () => {
  it("expands abbreviations and long forms", () => {
    const q = parseQuery("KYC requirements for NBFC");
    const flat = q.groups.map((g) => g.join("|"));
    expect(flat).toContain('"kyc"|"know your customer"');
    expect(flat).toContain('"nbfc"|"non banking financial"');
    expect(flat.some((g) => g.includes("requirements"))).toBe(false); // stopword
    const q2 = parseQuery("know your customer video");
    expect(q2.groups[0]).toEqual(['"know your customer"', '"kyc"']);
  });

  it("finds reference numbers and filters", () => {
    const q = parseQuery("RBI/2024-25/12 regulator:rbi from:2024 to:2025-06 -withdrawn");
    expect(q.refs).toEqual(["RBI/2024-25/12"]);
    expect(q.filters).toEqual({ regulator: "rbi", from: "2024-01-01", to: "2025-06-31" });
    expect(q.excluded).toEqual(["withdrawn"]);
    expect(q.groups).toEqual([]);
  });

  it("handles hyphenated and British/American spellings", () => {
    const q = parseQuery("cooperative bank authorisation");
    const flat = q.groups.flat();
    expect(flat).toContain('"co operative"');
    expect(flat).toContain('"authorization"');
  });

  it("never produces invalid FTS5 syntax", () => {
    const db = makeDB();
    const nasty = ['"unbalanced', "AND OR NOT", "foo* bar^ NEAR(x y)", "col:value", "'; DROP TABLE documents; --", "a-b-c d/e/f", "*", "(((", "नियम बैंक"];
    for (const s of nasty) {
      const m = buildMatch(parseQuery(s));
      if (!m) continue;
      expect(() => db.raw.prepare("SELECT COUNT(*) FROM passages_fts WHERE passages_fts MATCH ?").get(m)).not.toThrow();
    }
  });

  it("adds a prefix to the last word only in AND mode", () => {
    const q = parseQuery("digital lend");
    expect(buildMatch(q)).toBe('"digital" AND "lend"*');
    expect(buildMatch(q, "or")).toBe('"digital" OR "lend"');
  });
});
