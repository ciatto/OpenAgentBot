import { expect, test } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { ChatHeader } from "../src/features/chat/ChatHeader";
import type { Bot } from "../src/types";

const agent: Bot = {
	id: "preview-agent",
	name: "Ciatto",
	nickname: "ciatto",
	role: "Assistente principal",
	autonomy_mode: "autonomous",
	instructions: "",
	memory: "",
	status: "active",
	revision: 1,
	personality: [],
	capabilities: [],
	responsibilities: [],
};
function renderHeader(open: boolean) {
	const noop = () => {};
	return renderToStaticMarkup(
		<ChatHeader
			bot={agent}
			providers={{ mode: "local", detections: [], accounts: [], models: {} }}
			threads={[]}
			activeThreadId="main"
			pinnedOnly={false}
			searchQuery=""
			sidePanelOpen={false}
			conversationSidebarOpen={open}
			onToggleMobileSidebar={noop}
			onChangeThread={noop}
			onCreateThread={noop}
			onChangeBotConfig={noop}
			onCompactContext={noop}
			onResetContext={noop}
			onSearchChange={noop}
			onTogglePinnedOnly={noop}
			onToggleSidePanel={noop}
			onEditBot={noop}
		/>,
	);
}
test("agent identity is rendered in the centered header with essential controls", () => {
	const html = renderHeader(false);
	expect(html).toContain('class="v2-header-identity"');
	expect(html).not.toContain("Assistente principal");
	expect(html).not.toContain("Autônomo");
	expect(html).not.toContain("v2-chat-autonomy");
	expect(html).toContain("<strong>Ciatto</strong>");
	expect(html).toContain('data-alive="true"');
	expect(html).toContain('data-state="idle"');
	expect(html).toContain('aria-label="Abrir conversas"');
	expect(html).toContain('aria-label="Buscar mensagens"');
	expect(html).toContain('aria-label="Abrir painel"');
	expect(html).toContain('aria-label="Opções da conversa"');
	expect(html).not.toContain('aria-label="Configurar modelo e contexto"');
});
test("conversation drawer trigger exposes its expanded state", () => {
	expect(renderHeader(true)).toMatch(
		/aria-expanded="true" aria-label="Abrir conversas"/,
	);
	expect(renderHeader(false)).toMatch(
		/aria-expanded="false" aria-label="Abrir conversas"/,
	);
});
