// Turns what a person types into a safe SQLite FTS5 query.
//
// The FTS tables use the unicode61 tokenizer with porter stemming, which
// splits on anything that is not a letter or digit. So "co-operative" is
// two tokens, and the query must match that. Every user word is quoted, so
// FTS5 syntax in the input ("AND", "*", ":", quotes) can never break the query.

export interface ParsedQuery {
  raw: string;
  /** Groups of alternatives. A document must match every group (AND mode). */
  groups: string[][];
  /** Terms the user excluded with a leading "-". */
  excluded: string[];
  /** Reference numbers found in the query, normalised. */
  refs: string[];
  filters: {
    regulator?: string;
    type?: string;
    entity?: string;
    topic?: string;
    from?: string;
    to?: string;
  };
}

const STOPWORDS = new Set(
  "a an and are as at be by can could do does for from has have how i if in into is it its may me my of on or our shall should so than that the their them then there these this those to under was were what when where which who why will with would about any all also am been being both each few more most other some such only own same too very just over again further once here new latest current regarding related relating per via whether rules rule regulation regulations circular circulars guidelines requirement requirements".split(
    " ",
  ),
);

// Abbreviations and their long forms; each direction becomes an alternative.
const SYNONYMS: [string, string][] = [
  ["kyc", "know your customer"],
  ["ckyc", "central kyc"],
  ["aml", "anti money laundering"],
  ["cft", "combating financing of terrorism"],
  ["pmla", "prevention of money laundering"],
  ["nbfc", "non banking financial"],
  ["hfc", "housing finance"],
  ["ucb", "urban co operative bank"],
  ["rrb", "regional rural bank"],
  ["sfb", "small finance bank"],
  ["mf", "mutual fund"],
  ["amc", "asset management company"],
  ["fpi", "foreign portfolio investor"],
  ["aif", "alternative investment fund"],
  ["pms", "portfolio management"],
  ["ia", "investment adviser"],
  ["ra", "research analyst"],
  ["cra", "credit rating agency"],
  ["rta", "registrar to an issue"],
  ["kra", "kyc registration agency"],
  ["dp", "depository participant"],
  ["pa", "payment aggregator"],
  ["ppi", "prepaid payment instrument"],
  ["pso", "payment system operator"],
  ["bc", "business correspondent"],
  ["dlg", "default loss guarantee"],
  ["lsp", "lending service provider"],
  ["ecb", "external commercial borrowing"],
  ["lrs", "liberalised remittance scheme"],
  ["fdi", "foreign direct investment"],
  ["odi", "overseas direct investment"],
  ["fema", "foreign exchange management"],
  ["npa", "non performing asset"],
  ["ecl", "expected credit loss"],
  ["crar", "capital to risk weighted assets"],
  ["lcr", "liquidity coverage ratio"],
  ["psl", "priority sector lending"],
  ["msme", "micro small and medium enterprises"],
  ["lodr", "listing obligations and disclosure requirements"],
  ["icdr", "issue of capital and disclosure requirements"],
  ["sast", "substantial acquisition of shares and takeovers"],
  ["pit", "prohibition of insider trading"],
  ["pfutp", "fraudulent and unfair trade practices"],
  ["brsr", "business responsibility and sustainability report"],
  ["odr", "online dispute resolution"],
  ["reit", "real estate investment trust"],
  ["invit", "infrastructure investment trust"],
  ["sgb", "sovereign gold bond"],
  ["cic", "credit information company"],
  ["mii", "market infrastructure institution"],
  ["f&o", "futures and options"],
  ["fo", "futures and options"],
  ["ipo", "initial public offer"],
  ["qip", "qualified institutions placement"],
  ["cbs", "core banking"],
  ["upi", "unified payments interface"],
  ["neft", "national electronic funds transfer"],
  ["rtgs", "real time gross settlement"],
];

// Spellings that the stemmer does not unify.
const VARIANTS: [RegExp, string][] = [
  [/isation$/, "ization"],
  [/ization$/, "isation"],
  [/ise$/, "ize"],
  [/ize$/, "ise"],
  [/ised$/, "ized"],
  [/ized$/, "ised"],
  [/^cooperative$/, "co operative"],
  [/^cooperatives$/, "co operatives"],
  [/^email$/, "e mail"],
  [/^emandate$/, "e mandate"],
];

const REF_PATTERNS = [
  /\bRBI\/(?:[A-Z]{2,6}\/)?\d{4}-\d{2,4}\/\d{1,4}\b/gi,
  /\b[A-Z]{2,8}(?:\.[A-Za-z0-9()&]{1,12}){1,6}\.?\s?(?:No\.?\s?)?\d{1,5}\/[0-9A-Za-z.\-]{2,20}\/\d{4}-\d{2,4}\b/g,
  /\bSEBI\/HO\/[A-Za-z0-9()_.\-]+(?:\/[A-Za-z0-9()_.\-]+){1,7}\/\d{4}\/\d{1,5}\b/gi,
  /\bHO\/\d{1,4}\/\d{1,4}\/\(\d+\)\d{4}-[A-Z]+(?:-[A-Z0-9]+)*(?:\/[A-Z0-9]+)+\/\d{4}\b/gi,
  /\b(?:SEBI\/)?(?:CIR|MRD|IMD|CFD|MIRSD)\/[A-Za-z0-9()\-]+(?:\/[A-Za-z0-9()\-]+){1,5}\/\d{4}\b/gi,
];

export function normalizeRef(s: string): string {
  return s.replace(/\s+/g, "").toUpperCase().replace(/[.,;:]+$/, "");
}

/** Splits text the way unicode61 does: runs of letters and digits. */
export function tokens(s: string): string[] {
  return s.toLowerCase().match(/[\p{L}\p{N}\p{M}]+/gu) ?? [];
}

function quote(t: string): string {
  return `"${t.replace(/"/g, '""')}"`;
}

const FILTER_KEYS: Record<string, keyof ParsedQuery["filters"]> = {
  regulator: "regulator",
  reg: "regulator",
  type: "type",
  entity: "entity",
  for: "entity",
  topic: "topic",
  from: "from",
  since: "from",
  to: "to",
  until: "to",
  before: "to",
};

function normDate(v: string, end: boolean): string | undefined {
  const m = v.match(/^(\d{4})(?:-(\d{1,2}))?(?:-(\d{1,2}))?$/);
  if (!m) return undefined;
  const y = m[1];
  const mo = m[2] ? m[2].padStart(2, "0") : end ? "12" : "01";
  const d = m[3] ? m[3].padStart(2, "0") : end ? (m[2] ? "31" : "31") : "01";
  return `${y}-${mo}-${d}`;
}

export function parseQuery(input: string): ParsedQuery {
  const raw = (input ?? "").slice(0, 400);
  const out: ParsedQuery = { raw, groups: [], excluded: [], refs: [], filters: {} };
  let text = raw;

  // Reference numbers first, so their slashes and dots are not split up.
  for (const re of REF_PATTERNS) {
    text = text.replace(re, (m) => {
      const n = normalizeRef(m);
      if (!out.refs.includes(n)) out.refs.push(n);
      return " ";
    });
  }

  // Quoted phrases.
  const phrases: string[] = [];
  text = text.replace(/"([^"]{1,200})"/g, (_, p: string) => {
    const t = tokens(p);
    if (t.length) phrases.push(t.join(" "));
    return " ";
  });

  // field:value filters and -exclusions.
  const words: string[] = [];
  for (const w of text.split(/\s+/)) {
    if (!w) continue;
    const kv = w.match(/^([a-z]+):(.+)$/i);
    if (kv && FILTER_KEYS[kv[1].toLowerCase()]) {
      const key = FILTER_KEYS[kv[1].toLowerCase()];
      const val = kv[2].toLowerCase();
      if (key === "from" || key === "to") {
        const d = normDate(val, key === "to");
        if (d) out.filters[key] = d;
      } else {
        out.filters[key] = val.replace(/[^a-z0-9_]/g, "");
      }
      continue;
    }
    if (w.startsWith("-") && w.length > 1) {
      out.excluded.push(...tokens(w.slice(1)));
      continue;
    }
    words.push(w);
  }

  // Long forms in the remaining text become one group with the abbreviation.
  let rest = " " + tokens(words.join(" ")).join(" ") + " ";
  for (const [abbr, long] of SYNONYMS) {
    const lt = " " + tokens(long).join(" ") + " ";
    if (lt.trim() && rest.includes(lt)) {
      out.groups.push([quote(lt.trim()), quote(tokens(abbr).join(" "))]);
      rest = rest.replace(lt, " ");
    }
  }

  for (const p of phrases) out.groups.push([quote(p)]);

  // Remaining single words; drop stopwords unless nothing would be left.
  const restTokens = rest.split(" ").filter(Boolean);
  const content = restTokens.filter((t) => !STOPWORDS.has(t));
  const use = content.length > 0 || out.groups.length > 0 ? content : restTokens;
  const seen = new Set<string>();
  for (const t of use) {
    if (seen.has(t)) continue;
    seen.add(t);
    const alts = [quote(t)];
    for (const [abbr, long] of SYNONYMS) {
      if (tokens(abbr).join(" ") === t) alts.push(quote(tokens(long).join(" ")));
    }
    for (const [re, rep] of VARIANTS) {
      if (re.test(t)) alts.push(quote(t.replace(re, rep)));
    }
    out.groups.push(alts);
  }
  return out;
}

/**
 * Builds the FTS5 MATCH expression. In "and" mode every group must match; in
 * "or" mode any group may (used when AND finds too little). The last bare
 * word gets a prefix match so half-typed words still work.
 */
export function buildMatch(q: ParsedQuery, mode: "and" | "or" = "and"): string | null {
  if (q.groups.length === 0) return null;
  const parts = q.groups.map((alts, i) => {
    const isLast = i === q.groups.length - 1;
    const withPrefix = alts.map((a, j) => {
      // prefix only on a single bare token of 3+ characters, as typed
      const inner = a.slice(1, -1);
      if (isLast && j === 0 && !inner.includes(" ") && inner.length >= 3 && mode === "and") return `${a}*`;
      return a;
    });
    return withPrefix.length > 1 ? `(${withPrefix.join(" OR ")})` : withPrefix[0];
  });
  let expr = parts.join(mode === "and" ? " AND " : " OR ");
  if (q.excluded.length) {
    expr = `(${expr}) NOT (${q.excluded.map(quote).join(" OR ")})`;
  }
  return expr;
}

/** Content words of a text, for overlap checks. */
export function contentWords(s: string): string[] {
  return tokens(s).filter((t) => t.length > 2 && !STOPWORDS.has(t));
}
