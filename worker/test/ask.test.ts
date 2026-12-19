import { afterEach, describe, expect, it, vi } from "vitest";
import { ask, verifyAnswer, type Source } from "../src/ask";
import { testEnv } from "./helpers";

const src = (n: number, text: string): Source => ({
  n,
  documentId: `d${n}`,
  ord: 0,
  title: `Doc ${n}`,
  slug: "doc",
  regulator: "rbi",
  number: null,
  issuedOn: null,
  status: "active",
  officialUrl: "https://x",
  text,
});

describe("verifyAnswer", () => {
  it("removes citations to passages that do not exist", () => {
    const v = verifyAnswer("Banks must report frauds within seven days [1][7].", [src(1, "Banks must report frauds within seven days of detection.")]);
    expect(v.answer).toBe("Banks must report frauds within seven days [1].");
    expect(v.cited).toEqual([1]);
    expect(v.warnings[0]).toMatch(/\[7\]/);
  });

  it("flags sentences whose words are not in the cited passage", () => {
    const v = verifyAnswer("Insurance companies need solvency margins of three hundred percent always [1].", [src(1, "Banks must report frauds within seven days.")]);
    expect(v.warnings.some((w) => /wording not found/.test(w))).toBe(true);
  });
});

describe("ask", () => {
  afterEach(() => vi.restoreAllMocks());

  it("returns passages without a model, following supersession", async () => {
    const env = testEnv();
    const r = await ask(env.DB, "Are default loss guarantee arrangements permitted?");
    expect(r.mode).toBe("extractive");
    const docs = r.sources.map((s) => s.documentId);
    expect(docs).toContain("rbi-200");
    expect(docs).toContain("rbi-100");
  });

  it("answers with verified citations using a model", async () => {
    const env = testEnv();
    const calls: string[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_url: string, init: RequestInit) => {
        const body = JSON.parse(String(init.body));
        calls.push(body.messages[0].content.slice(0, 20));
        const content = body.response_format
          ? JSON.stringify({ queries: ["default loss guarantee cap"] })
          : "Yes. An RE may enter into default loss guarantee arrangements with a lending service provider, capped at five per cent of the loan portfolio [1]. Earlier guidelines did not permit them [9].";
        return new Response(JSON.stringify({ choices: [{ message: { content } }] }), { status: 200 });
      }),
    );
    const r = await ask(env.DB, "Is default loss guarantee allowed and what is the cap?", { llm: { baseUrl: "https://llm.test", apiKey: "k", model: "m" } });
    expect(calls.length).toBe(2); // rewrite + answer
    expect(r.mode).toBe("answer");
    expect(r.answer).toContain("[1]");
    expect(r.answer).not.toContain("[9]");
    expect(r.cited).toEqual([1]);
    expect(r.sources[0].documentId).toBe("rbi-200");
  });

  it("reports not found when the model says so", async () => {
    const env = testEnv();
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => new Response(JSON.stringify({ choices: [{ message: { content: "NOT_FOUND" } }] }), { status: 200 })),
    );
    const r = await ask(env.DB, "mutual fund expense ratio disclosure", { llm: { baseUrl: "https://llm.test", apiKey: "k", model: "m" } });
    expect(r.mode).toBe("not_found");
  });
});
