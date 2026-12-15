import { describe, expect, test } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { encodeQRMatrix, qrMatrixToSvgPath } from "../src/features/runners/qr";
import { RunnersPanel } from "../src/features/runners/RunnersPanel";
import { DesktopPane } from "../src/features/sidepanel/DesktopPane";

describe("v3 Stage 4 Remote Desktop, QR Pairing, Host Manager & Extension UI", () => {
	test("encodes ciatto://pair deep link into deterministic QR SVG matrix", () => {
		const matrix = encodeQRMatrix(
			"ciatto://pair?code=pair_abc123&kind=mobile&server=https%3A%2F%2Fbot.ciatto.app",
		);
		expect(matrix.length).toBeGreaterThanOrEqual(21);
		expect(matrix.length).toBe(matrix[0].length);
		const path = qrMatrixToSvgPath(matrix);
		expect(path.startsWith("M0,0")).toBe(true);
	});

	test("RunnersPanel renders QR pairing, Host Manager, Chrome Extension, and Auto-Updater", () => {
		const html = renderToStaticMarkup(
			<RunnersPanel
				initialRunners={[
					{
						id: "r1",
						workspace_id: "ws1",
						name: "Mac Lab",
						os: "darwin",
						arch: "arm64",
						status: "online",
					},
				]}
				initialInvites={[
					{
						id: "pinv_1",
						code: "pair_demo",
						kind: "mobile",
						label: "iPhone Studio",
						permissions: ["read", "write"],
						expires_at: "2027-01-01T00:00:00Z",
						deep_link:
							"ciatto://pair?code=pair_demo&kind=mobile&server=http%3A%2F%2Flocalhost%3A8787",
						qr_payload:
							"ciatto://pair?code=pair_demo&kind=mobile&server=http%3A%2F%2Flocalhost%3A8787",
					},
				]}
				initialHosts={[
					{
						id: "h1",
						name: "VPS Produção",
						base_url: "https://bot.ciatto.app",
						has_token: true,
						status: "online",
					},
				]}
				initialExtension={{
					connected: true,
					tabs: [
						{
							tab_id: 9,
							window_id: 1,
							title: "X / Ciatto",
							url: "https://x.com/home",
							active: true,
							is_x: true,
						},
					],
				}}
			/>,
		);
		expect(html).toContain("Parear dispositivo");
		expect(html).toContain("Servidores");
		expect(html).toContain("VPS Produção");
		expect(html).toContain("Extensão Chrome");
		expect(html).toContain("Atualizações desktop");
		expect(html).toContain("QR Code de pareamento Ciatto");
	});

	test("DesktopPane renders Live Stream and WebRTC P2P controls", () => {
		const html = renderToStaticMarkup(
			<DesktopPane
				initialStatus={{
					supported: true,
					platform: "darwin",
					screenshot_available: true,
					input_available: true,
				}}
			/>,
		);
		expect(html).toContain("Ao vivo");
		expect(html).toContain("WebRTC P2P");
	});
});
