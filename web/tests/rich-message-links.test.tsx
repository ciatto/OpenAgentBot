import { describe, expect, test } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { RichMessage, safeAssetSrc, safeLinkHref } from "../src/primitives";

describe("RichMessage links and generated images", () => {
	test("renders markdown and bare http(s) links safely in a new tab", () => {
		const html = renderToStaticMarkup(
			<RichMessage
				content={
					"Fonte: [Banco Central](https://www.bcb.gov.br/cambio) e https://go.dev/dl/."
				}
			/>,
		);
		expect(html).toContain('href="https://www.bcb.gov.br/cambio"');
		expect(html).toContain(">Banco Central</a>");
		expect(html).toContain('href="https://go.dev/dl/"');
		expect(html).toContain('rel="noopener noreferrer nofollow"');
		expect(html).toContain('target="_blank"');
	});

	test("never renders dangerous or credentialed links", () => {
		const html = renderToStaticMarkup(
			<RichMessage
				content={
					"[x](javascript:alert(1)) [y](data:text/html,hi) [z](https://u:p@evil.test/)"
				}
			/>,
		);
		expect(html).not.toContain("<a ");
		expect(html).not.toContain("javascript:");
		expect(safeLinkHref("https://u:p@evil.test/")).toBeNull();
		expect(safeLinkHref("ftp://x.test/")).toBeNull();
	});

	test("renders only signed same-origin asset images", () => {
		const ok = "/api/assets/asset_123?sig=abcdefghijklmnopqrstuvwxyz012345";
		const html = renderToStaticMarkup(
			<RichMessage content={"![Logo gerado](" + ok + ")"} />,
		);
		expect(html).toContain("<img");
		expect(html).toContain('src="' + ok.replace("&", "&amp;") + '"');
		for (const bad of [
			"https://evil.test/a.png",
			"/api/assets/asset_123",
			"/api/assets/../x?sig=abcdefghijklmnopqrstuvwxyz",
			"javascript:alert(1)",
		]) {
			expect(safeAssetSrc(bad)).toBeNull();
			expect(
				renderToStaticMarkup(<RichMessage content={"![x](" + bad + ")"} />),
			).not.toContain("<img");
		}
	});
});
