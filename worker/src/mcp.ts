// Model Context Protocol server over streamable HTTP (JSON responses), so
// Claude, ChatGPT and other agents can use Niyam as a tool:
//   POST /mcp  with JSON-RPC 2.0 messages.
import type { DB } from "./env";
import { search } from "./search";
import { deadlines, getDocument, getEdges, getEvents, getObligations, getPassages, getSummaries, parseList } from "./data";
import { gatherSources } from "./ask";

export const PROTOCOL_VERSION = "2025-06-18";

interface RpcRequest {
  jsonrpc: "2.0";
  id?: string | number | null;
  method: string;
  params?: Record<string, unknown>;
}

const TOOLS = [
  {
    name: "search_regulations",
    description:
      "Search RBI and SEBI circulars, notifications, master directions and regulations. Returns documents with id, title, number, date, status (active / superseded / withdrawn), official URL and a matching snippet. Supports reference numbers (e.g. RBI/2024-25/12) and filters.",
    inputSchema: {
      type: "object",
      properties: {
        query: { type: "string", description: "Keywords or a reference number" },
        regulator: { type: "string", enum: ["rbi", "sebi"] },
        from: { type: "string", description: "Issued on or after (YYYY-MM-DD)" },
        to: { type: "string", description: "Issued on or before (YYYY-MM-DD)" },
        in_force_only: { type: "boolean", description: "Exclude superseded and withdrawn documents" },
        limit: { type: "integer", minimum: 1, maximum: 25 },
      },
      required: ["query"],
    },
  },
  {
    name: "find_passages",
    description:
      "Find the passages most relevant to a question across all documents (or within one document), with the text, for answering questions with citations.",
    inputSchema: {
      type: "object",
      properties: {
        question: { type: "string" },
        regulator: { type: "string", enum: ["rbi", "sebi"] },
        document_id: { type: "string" },
        limit: { type: "integer", minimum: 1, maximum: 12 },
      },
      required: ["question"],
    },
  },
  {
    name: "get_document",
    description:
      "Get one document by id: metadata, summary, effective dates and deadlines, obligations, and its text (paged by passage).",
    inputSchema: {
      type: "object",
      properties: {
        id: { type: "string" },
        from_passage: { type: "integer", minimum: 0 },
        max_passages: { type: "integer", minimum: 1, maximum: 60 },
      },
      required: ["id"],
    },
  },
  {
    name: "get_amendments",
    description:
      "Get the amendment graph around a document: what it amends, supersedes, withdraws or cites, and which later documents amend, supersede or withdraw it.",
    inputSchema: { type: "object", properties: { id: { type: "string" } }, required: ["id"] },
  },
  {
    name: "list_deadlines",
    description: "List effective dates and compliance deadlines found in documents, optionally for one type of regulated entity.",
    inputSchema: {
      type: "object",
      properties: {
        from: { type: "string", description: "YYYY-MM-DD, default today" },
        to: { type: "string" },
        entity: { type: "string", description: "e.g. nbfc, commercial_bank, stock_broker, mutual_fund, listed_entity" },
        regulator: { type: "string", enum: ["rbi", "sebi"] },
        kind: { type: "string", enum: ["effective", "deadline"] },
      },
    },
  },
];

function ok(id: RpcRequest["id"], result: unknown) {
  return { jsonrpc: "2.0", id: id ?? null, result };
}
function fail(id: RpcRequest["id"], code: number, message: string) {
  return { jsonrpc: "2.0", id: id ?? null, error: { code, message } };
}

function text(value: unknown, siteUrl: string) {
  const json = JSON.stringify(value, null, 2);
  return {
    content: [{ type: "text", text: json + `\n\nSource: ${siteUrl} — not legal advice; rely on the official documents linked.` }],
    structuredContent: value,
  };
}

function docUrl(siteUrl: string, id: string, slug: string) {
  return `${siteUrl}/d/${id}/${slug}`;
}

async function callTool(db: DB, siteUrl: string, name: string, args: Record<string, unknown>) {
  const str = (k: string) => (typeof args[k] === "string" ? (args[k] as string) : undefined);
  const int = (k: string, def: number, max: number) => {
    const v = Number(args[k]);
    return Number.isFinite(v) && v > 0 ? Math.min(Math.floor(v), max) : def;
  };
  switch (name) {
    case "search_regulations": {
      const q = str("query");
      if (!q) throw new Error("query is required");
      const r = await search(db, {
        q,
        regulator: str("regulator"),
        from: str("from"),
        to: str("to"),
        inForce: args.in_force_only === true,
        limit: int("limit", 10, 25),
      });
      return text(
        {
          total: r.total,
          results: r.hits.map((h) => ({
            id: h.doc.id,
            title: h.doc.title,
            regulator: h.doc.regulator,
            type: h.doc.doc_type,
            number: h.doc.number,
            issued_on: h.doc.issued_on,
            status: h.doc.status,
            summary: h.doc.summary,
            snippet: h.snippet?.replace(/[\u0001\u0002]/g, ""),
            official_url: h.doc.official_url,
            niyam_url: docUrl(siteUrl, h.doc.id, h.doc.slug),
          })),
        },
        siteUrl,
      );
    }
    case "find_passages": {
      const q = str("question");
      if (!q) throw new Error("question is required");
      const sources = await gatherSources(db, [q], { regulator: str("regulator"), documentId: str("document_id"), max: int("limit", 8, 12) });
      return text(
        {
          passages: sources.map((s) => ({
            n: s.n,
            document_id: s.documentId,
            title: s.title,
            number: s.number,
            issued_on: s.issuedOn,
            status: s.status,
            note: s.note,
            text: s.text,
            cite_url: `${docUrl(siteUrl, s.documentId, s.slug)}#p-${s.ord}`,
            official_url: s.officialUrl,
          })),
        },
        siteUrl,
      );
    }
    case "get_document": {
      const id = str("id");
      if (!id) throw new Error("id is required");
      const d = await getDocument(db, id);
      if (!d) throw new Error(`no document ${id}`);
      const from = int("from_passage", 0, 100000) || 0;
      const max = int("max_passages", 20, 60);
      const [passages, events, obligations, summaries] = await Promise.all([
        getPassages(db, id, from, max),
        getEvents(db, id),
        getObligations(db, id),
        getSummaries(db, id),
      ]);
      return text(
        {
          id: d.id,
          title: d.title,
          regulator: d.regulator,
          type: d.doc_type,
          number: d.number,
          issued_on: d.issued_on,
          status: d.status,
          status_note: d.status_note,
          addressees: d.addressees,
          entities: parseList(d.entities),
          topics: parseList(d.topics),
          summary: summaries.plain?.text ?? d.summary,
          what_changed: summaries.what_changed?.text,
          dates: events.map((e) => ({ kind: e.kind, date: e.on_date, text: e.text })),
          obligations: obligations.map((o) => ({ text: o.text, due: o.due_on })),
          passages: passages.map((p) => ({ n: p.ord, page: p.page, text: p.text })),
          next_passage: passages.length === max ? from + max : null,
          official_url: d.official_url,
          pdf_url: d.pdf_url,
          niyam_url: docUrl(siteUrl, d.id, d.slug),
        },
        siteUrl,
      );
    }
    case "get_amendments": {
      const id = str("id");
      if (!id) throw new Error("id is required");
      const e = await getEdges(db, id);
      const map = (rows: typeof e.out, dir: "out" | "in") =>
        rows.map((r) => ({
          relation: r.relation,
          document_id: dir === "out" ? r.to_id : r.from_id,
          reference: r.target_label ?? r.target,
          title: r.other_title,
          issued_on: r.other_issued_on,
          status: r.other_status,
          evidence: r.evidence,
        }));
      return text({ id, this_document: map(e.out, "out"), by_later_documents: map(e.in, "in") }, siteUrl);
    }
    case "list_deadlines": {
      const today = new Date().toISOString().slice(0, 10);
      const rows = await deadlines(db, {
        fromDate: str("from") ?? today,
        toDate: str("to"),
        entity: str("entity"),
        regulator: str("regulator"),
        kind: str("kind"),
      });
      return text(
        {
          events: rows.map((r) => ({
            date: r.on_date,
            kind: r.kind,
            document_id: r.document_id,
            title: r.title,
            number: r.number,
            text: r.text,
            niyam_url: docUrl(siteUrl, r.document_id, r.slug ?? ""),
          })),
        },
        siteUrl,
      );
    }
    default:
      throw new Error(`unknown tool ${name}`);
  }
}

/** Handles one JSON-RPC message or a batch. Returns null for notifications. */
export async function handleMcp(db: DB, siteUrl: string, body: unknown): Promise<unknown | null> {
  if (Array.isArray(body)) {
    const out = (await Promise.all(body.map((m) => handleOne(db, siteUrl, m)))).filter((x) => x !== null);
    return out.length ? out : null;
  }
  return handleOne(db, siteUrl, body);
}

async function handleOne(db: DB, siteUrl: string, msg: unknown): Promise<unknown | null> {
  const req = msg as RpcRequest;
  if (!req || req.jsonrpc !== "2.0" || typeof req.method !== "string") {
    return fail(req?.id ?? null, -32600, "invalid request");
  }
  const isNotification = req.id === undefined;
  try {
    switch (req.method) {
      case "initialize":
        return ok(req.id, {
          protocolVersion: PROTOCOL_VERSION,
          capabilities: { tools: { listChanged: false } },
          serverInfo: { name: "niyam", title: "Niyam: Indian regulation search", version: "0.1.0" },
          instructions:
            "Search and read RBI and SEBI documents. Cite the official_url or niyam_url of every document you rely on, check the status field (superseded documents are no longer in force), and tell users this is not legal advice.",
        });
      case "notifications/initialized":
      case "notifications/cancelled":
        return null;
      case "ping":
        return ok(req.id, {});
      case "tools/list":
        return ok(req.id, { tools: TOOLS });
      case "tools/call": {
        const name = String(req.params?.name ?? "");
        const args = (req.params?.arguments ?? {}) as Record<string, unknown>;
        try {
          return ok(req.id, await callTool(db, siteUrl, name, args));
        } catch (e) {
          return ok(req.id, { content: [{ type: "text", text: `Error: ${(e as Error).message}` }], isError: true });
        }
      }
      default:
        return isNotification ? null : fail(req.id, -32601, `method not found: ${req.method}`);
    }
  } catch (e) {
    return fail(req.id, -32603, (e as Error).message);
  }
}
