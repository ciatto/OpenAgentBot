import { ChatProtocolError } from "./openai-chat-protocol.ts";
import { Buffer } from "node:buffer";

const limit = 16_384;
const optional = new Set(["availability", "active-routines", "skills", "roster"]);
type Layout = Array<[string, number, string]>;

function required(text: string, layout?: Layout): string {
  if (!layout) return text;
  let offset = 0, kept = "";
  for (const [id, length] of layout) {
    if (!Number.isSafeInteger(length) || length < 0) return text;
    if (!optional.has(id)) kept += text.slice(offset, offset + length);
    offset += length;
  }
  return offset === text.length ? kept : text;
}

export function museContext(model: string, stable: string, volatile: string, stableLayout?: Layout, volatileLayout?: Layout, preview?: Messages) {
  if (model !== "muse/chat") return { stable, volatile };
  const original = preview ?? [{ role: "system", content: stable }, { role: "user", content: volatile }];
  if (measure(original).total <= limit) return { stable, volatile };
  const reduced = { stable: required(stable, stableLayout), volatile: required(volatile, volatileLayout) };
  const omitted = Buffer.byteLength(stable) + Buffer.byteLength(volatile) - Buffer.byteLength(reduced.stable) - Buffer.byteLength(reduced.volatile);
  if (omitted) console.info("muse/chat optional context omitted (bytes)", omitted);
  return reduced;
}

type Messages = readonly { role: string; content: string | null | readonly { type: string; text?: string }[] }[];

function measure(messages: Messages) {
  let system = 0, history = 0, current = 0, framing = 0, count = 0;
  for (const [index, message] of messages.entries()) {
    const body = message.content;
    if (Array.isArray(body) && body.some(part => part.type !== "text")) throw new MusePromptLimitError("muse/chat requires text input.");
    const text = typeof body === "string" ? body : body?.map(part => part.text ?? "").join("\n") ?? "";
    if (!text.trim()) continue;
    const size = Buffer.byteLength(text);
    if (message.role === "system" || message.role === "developer") system += size;
    else if (index === messages.length - 1) current += size;
    else history += size;
    framing += Buffer.byteLength(message.role) + 2 + (count++ ? 2 : 0);
  }
  if (count === 1) framing = 0;
  const total = system + history + current + framing;
  return { system, history, current, framing, total, limit };
}

export class MusePromptLimitError extends ChatProtocolError {}

export function museBudget(model: string, messages: Messages) {
  if (model !== "muse/chat") return;
  const bytes = measure(messages);
  if (bytes.total > limit) throw new MusePromptLimitError("muse/chat exceeds its UTF-8 byte limit. Start a shorter conversation while preserving the conversation context. " + JSON.stringify(bytes));
  return bytes;
}
