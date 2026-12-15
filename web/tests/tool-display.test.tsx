import { expect, test } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { MessageCard } from "../src/features/chat/MessageCard";
import { toolDisplay } from "../src/features/chat/tool-display";
import type { Message } from "../src/types";

test("structured MCP arguments and results render without crashing the message", () => {
	const message: Message = {
		id: "qa-message",
		seq: 1,
		channel_id: "ciatto",
		sender_id: "ciatto",
		sender_name: "Ciatto",
		role: "bot",
		content: "Consulta concluída",
		status: "complete",
		created_at: "2026-12-06T00:00:00Z",
		tool_calls: [
			{
				id: "qa-tool",
				name: "catalog",
				status: "completed",
				arguments: { limit: 3, queries: ["demo"] },
				result: {
					items: [{ name: "demo", token: "secret-fixture" }],
					count: 1,
				},
			},
		],
	};
	const html = renderToStaticMarkup(<MessageCard message={message} />);
	expect(html).toContain("Consulta concluída");
	expect(html).toContain("queries");
	expect(html).toContain("[oculto]");
	expect(html).not.toContain("secret-fixture");
});
test("tool text handles serialized JSON, scalar values and bounded previews", () => {
	expect(
		toolDisplay('{"access_token":"secret-fixture","count":2}'),
	).not.toContain("secret-fixture");
	expect(toolDisplay(0)).toBe("0");
	expect(toolDisplay(false)).toBe("false");
	expect(toolDisplay("normal output")).toBe("normal output");
	expect(toolDisplay({ data: "x".repeat(100000) }).length).toBeLessThan(17000);
});
