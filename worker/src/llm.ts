// OpenAI-compatible chat completions. Works with Gemini's OpenAI endpoint,
// Groq, OpenRouter, OpenAI and local servers. Keys are used for the one call
// and never stored or logged.

export interface LLMConfig {
  baseUrl: string;
  apiKey: string;
  model: string;
}

export const PROVIDERS: Record<string, { baseUrl: string; model: string; label: string }> = {
  gemini: { baseUrl: "https://generativelanguage.googleapis.com/v1beta/openai", model: "gemini-2.5-flash", label: "Google Gemini" },
  groq: { baseUrl: "https://api.groq.com/openai/v1", model: "llama-3.3-70b-versatile", label: "Groq" },
  openrouter: { baseUrl: "https://openrouter.ai/api/v1", model: "meta-llama/llama-3.3-70b-instruct:free", label: "OpenRouter" },
  openai: { baseUrl: "https://api.openai.com/v1", model: "gpt-4o-mini", label: "OpenAI" },
};

export interface ChatMessage {
  role: "system" | "user" | "assistant";
  content: string;
}

export class LLMError extends Error {
  constructor(
    message: string,
    public status: number,
  ) {
    super(message);
  }
}

/** Reads a user-supplied provider config from request headers. */
export function configFromHeaders(h: Headers): LLMConfig | null {
  const key = h.get("x-llm-key")?.trim();
  if (!key) return null;
  const provider = (h.get("x-llm-provider") || "gemini").toLowerCase();
  const p = PROVIDERS[provider];
  const base = h.get("x-llm-base")?.trim();
  const baseUrl = provider === "custom" && base && /^https:\/\//.test(base) ? base.replace(/\/+$/, "") : p?.baseUrl;
  if (!baseUrl) return null;
  const model = h.get("x-llm-model")?.trim() || p?.model || "";
  if (!model) return null;
  return { baseUrl, apiKey: key, model };
}

export async function chat(cfg: LLMConfig, messages: ChatMessage[], opts: { maxTokens?: number; json?: boolean } = {}): Promise<string> {
  const body: Record<string, unknown> = {
    model: cfg.model,
    messages,
    temperature: 0.1,
    max_tokens: opts.maxTokens ?? 900,
  };
  if (opts.json) body.response_format = { type: "json_object" };
  const res = await fetch(cfg.baseUrl + "/chat/completions", {
    method: "POST",
    headers: { authorization: `Bearer ${cfg.apiKey}`, "content-type": "application/json" },
    body: JSON.stringify(body),
    signal: AbortSignal.timeout(45_000),
  });
  if (!res.ok) {
    const text = (await res.text()).slice(0, 300);
    throw new LLMError(`model provider returned ${res.status}: ${text}`, res.status);
  }
  const data = (await res.json()) as { choices?: { message?: { content?: string } }[] };
  const content = data.choices?.[0]?.message?.content;
  if (typeof content !== "string") throw new LLMError("model returned no text", 502);
  return content.trim();
}
