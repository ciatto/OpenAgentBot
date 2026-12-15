import { expect, test } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { MemoryPane } from "../src/features/sidepanel/MemoryPane";
import type { Bot, MemoryItem } from "../src/types";
const bot: Bot = {
	id: "agent-a",
	name: "Ciatto",
	nickname: "ciatto",
	role: "Assistente principal",
	instructions: "",
	memory: "Nota exclusiva A",
	status: "active",
	revision: 1,
	personality: [],
	capabilities: [],
	responsibilities: [],
};
const entry = (
	id: string,
	bot_id: string,
	title: string,
	status = "open",
): MemoryItem => ({
	id,
	bot_id,
	title,
	status,
	kind: "decision",
	content: title,
});
test("memory panel separates shared and agent-specific active records", () => {
	const html = renderToStaticMarkup(
		<MemoryPane
			bot={bot}
			pinnedMessages={[]}
			memoryItems={[
				entry("a", "agent-a", "Decisão A"),
				entry("b", "agent-b", "Decisão B"),
				entry("shared", "", "Decisão coletiva"),
				entry("old", "", "Registro arquivado", "archived"),
			]}
		/>,
	);
	expect(html).toContain("Nota exclusiva A");
	expect(html).toContain("Memórias de Trabalho (1)");
	expect(html).toContain("Decisão A");
	expect(html).toContain("Memória compartilhada (1)");
	expect(html).toContain("Decisão coletiva");
	expect(html).not.toContain("Decisão B");
	expect(html).not.toContain("Registro arquivado");
});
