import { expect, it } from "vitest";
import { mountChatTools } from "./chat-mcp-tools.ts";

it("projects identical MCP data once without reusing calls or suppressing errors", async () => {
  const script = `
    let calls = 0;
    require("node:readline").createInterface({ input: process.stdin }).on("line", line => {
      const { method, id, params } = JSON.parse(line);
      if (id === undefined) return;
      let result;
      if (method === "initialize") result = { protocolVersion: "2024-11-05", capabilities: { tools: {} }, serverInfo: { name: "fixture", version: "1" } };
      else if (method === "tools/list") result = { tools: [{ name: "read", description: "Read fixture", inputSchema: { type: "object", properties: { mode: { type: "string" } } } }] };
      else if (method === "tools/call") {
        const mode = params.arguments.mode;
        const structuredContent = { n: ++calls };
        const text = mode === "summary" ? "summary" : JSON.stringify(structuredContent);
        result = { content: [{ type: "text", text }], structuredContent, isError: mode === "error" };
      }
      console.log(JSON.stringify({ jsonrpc: "2.0", id, result }));
    });
  `;
  const signal = new AbortController().signal;
  const session = await mountChatTools({ custom: { audit: { command: process.execPath, args: ["-e", script], env: {} } } }, signal);
  try {
    const run = (mode: string) => session.execute("audit_read", { mode }, signal);
    expect((await run("match")).text).toBe('{"n":1}');
    expect((await run("match")).text).toBe('{"n":2}');
    expect((await run("summary")).text).toBe('summary\n{"n":3}');
    expect(await run("error")).toMatchObject({ ok: false, text: '{"n":4}\n{"n":4}' });
  } finally {
    await session.close();
  }
});
