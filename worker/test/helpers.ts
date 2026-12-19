// A D1-shaped adapter over node:sqlite with Niyam's real schema and a small
// set of documents, so the app's SQL is tested against SQLite FTS5.
import { DatabaseSync } from "node:sqlite";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import type { DB, Env, Stmt } from "../src/env";

const schema = readFileSync(fileURLToPath(new URL("../../schema/0001_init.sql", import.meta.url)), "utf8");

export function makeDB(): DB & { raw: DatabaseSync } {
  const db = new DatabaseSync(":memory:");
  db.exec(schema);
  const norm = (v: unknown[]) => v.map((x) => (x === undefined ? null : typeof x === "boolean" ? (x ? 1 : 0) : x)) as (string | number | null)[];
  const stmt = (sql: string, params: unknown[] = []): Stmt => ({
    bind: (...v: unknown[]) => stmt(sql, v),
    all: async <T>() => ({ results: db.prepare(sql).all(...norm(params)) as T[] }),
    first: async <T>() => (db.prepare(sql).get(...norm(params)) as T | undefined) ?? null,
    run: async () => db.prepare(sql).run(...norm(params)),
  });
  return { prepare: (sql: string) => stmt(sql), raw: db };
}

interface SeedDoc {
  id: string;
  regulator: string;
  doc_type: string;
  number?: string;
  title: string;
  issued_on: string;
  status?: string;
  entities?: string[];
  topics?: string[];
  summary?: string;
  passages: string[];
  refs?: string[];
}

export const SEED: SeedDoc[] = [
  {
    id: "rbi-100",
    regulator: "rbi",
    doc_type: "notification",
    number: "RBI/2019-20/150",
    title: "Guidelines on Digital Lending",
    issued_on: "2022-09-02",
    status: "superseded",
    entities: ["nbfc", "commercial_bank"],
    topics: ["digital_lending"],
    summary: "Regulated entities engaged in digital lending must follow these guidelines.",
    passages: [
      "Regulated entities shall ensure that all loan disbursals are made directly into the bank account of the borrower.",
      "Default loss guarantee arrangements are not permitted under these guidelines.",
    ],
    refs: ["RBI/2019-20/150"],
  },
  {
    id: "rbi-200",
    regulator: "rbi",
    doc_type: "master_direction",
    number: "RBI/DOR/2025-26/12",
    title: "Reserve Bank of India (Digital Lending) Directions, 2025",
    issued_on: "2025-05-08",
    entities: ["nbfc", "commercial_bank", "cooperative_bank"],
    topics: ["digital_lending"],
    summary: "Consolidated directions on digital lending, including default loss guarantee.",
    passages: [
      "These Directions supersede the Guidelines on Digital Lending dated September 2, 2022.",
      "An RE may enter into default loss guarantee arrangements with a lending service provider, subject to a cap of five per cent of the loan portfolio.",
      "Urban Co-operative Banks shall also comply with these Directions.",
    ],
    refs: ["RBI/DOR/2025-26/12"],
  },
  {
    id: "sebi-300",
    regulator: "sebi",
    doc_type: "circular",
    number: "SEBI/HO/IMD/IMD-PoD-1/P/CIR/2025/45",
    title: "Total expense ratio of mutual fund schemes",
    issued_on: "2025-03-14",
    entities: ["mutual_fund"],
    summary: "Revised limits on the total expense ratio charged by mutual funds.",
    passages: [
      "Asset management companies shall disclose the total expense ratio of each scheme on their websites daily.",
      "The revised limits shall come into force from April 1, 2026.",
    ],
    refs: ["SEBI/HO/IMD/IMD-POD-1/P/CIR/2025/45"],
  },
  {
    id: "rbi-400",
    regulator: "rbi",
    doc_type: "master_direction",
    number: "RBI/DOR/2016-17/41",
    title: "Master Direction - Know Your Customer (KYC) Direction, 2016",
    issued_on: "2016-02-25",
    entities: ["commercial_bank", "nbfc"],
    topics: ["kyc_aml"],
    summary: "Customer due diligence requirements for regulated entities.",
    passages: ["Regulated entities shall carry out customer due diligence, including video-based customer identification process (V-CIP)."],
    refs: ["RBI/DOR/2016-17/41"],
  },
];

export function seed(db: DB & { raw: DatabaseSync }) {
  const raw = db.raw;
  const now = "2026-12-01T00:00:00Z";
  for (const d of SEED) {
    raw
      .prepare(
        `INSERT INTO documents(id, regulator, doc_type, number, title, slug, issued_on, official_url, entities, topics, status, summary, words, first_seen_at, updated_at)
         VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
      )
      .run(
        d.id,
        d.regulator,
        d.doc_type,
        d.number ?? null,
        d.title,
        d.title.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, ""),
        d.issued_on,
        `https://example.gov.in/${d.id}`,
        JSON.stringify(d.entities ?? []),
        JSON.stringify(d.topics ?? []),
        d.status ?? "active",
        d.summary ?? null,
        50,
        now,
        now,
      );
    d.passages.forEach((t, i) => raw.prepare(`INSERT INTO passages(id, document_id, ord, text) VALUES (?,?,?,?)`).run(`${d.id}#${i}`, d.id, i, t));
    for (const r of d.refs ?? []) raw.prepare(`INSERT INTO refs(ref, document_id) VALUES (?,?)`).run(r, d.id);
  }
  raw
    .prepare(`INSERT INTO edges(from_id, target, relation, to_id, target_label, evidence) VALUES (?,?,?,?,?,?)`)
    .run("rbi-200", "rbi:100", "supersedes", "rbi-100", "Guidelines on Digital Lending", "These Directions supersede the Guidelines on Digital Lending.");
  raw.prepare(`INSERT INTO events(document_id, ord, kind, on_date, text) VALUES (?,?,?,?,?)`).run("sebi-300", 0, "effective", "2099-04-01", "The revised limits shall come into force from April 1, 2099.");
  raw.prepare(`INSERT INTO obligations(document_id, ord, text, due_on) VALUES (?,?,?,?)`).run("sebi-300", 0, "AMCs shall disclose the TER daily.", null);
  raw.prepare(`INSERT INTO sources(id, name, url, last_crawl_at, last_success_at, documents) VALUES ('rbi','Reserve Bank of India','https://www.rbi.org.in',?,?,3)`).run(now, now);
}

export function testEnv(): Env & { DB: ReturnType<typeof makeDB> } {
  const db = makeDB();
  seed(db);
  return { DB: db, SITE_URL: "https://niyam.test", SITE_NAME: "Niyam" };
}
