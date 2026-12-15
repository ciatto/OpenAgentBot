import { describe, expect, test } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { RichMessage } from "../src/primitives";

describe("RichMessage premium rendering", () => {
	test("renders markdown table as a real responsive table", () => {
		const html = renderToStaticMarkup(
			<RichMessage
				content={
					"| Nome | E-mail | Permissão |\n|---|---|---|\n| Elton | user@example.test | Admin |"
				}
			/>,
		);
		expect(html).toContain("<table");
		expect(html).toContain("<th>Nome</th>");
		expect(html).toContain("<td>Elton</td>");
		expect(html).not.toContain("|---|---|---|");
	});

	test("renders lists, headings and inline emphasis without raw markers", () => {
		const html = renderToStaticMarkup(
			<RichMessage
				content={
					"## Resultado\n- **Primeiro** item\n- Segundo item com `código`"
				}
			/>,
		);
		expect(html).toContain("cw-md-heading");
		expect(html).toContain("<ul");
		expect(html).toContain("<strong>Primeiro</strong>");
		expect(html).toContain("<code>código</code>");
		expect(html).not.toContain("## Resultado");
	});

	test("renders fenced code as a code block", () => {
		const fence = String.fromCharCode(96).repeat(3);
		const html = renderToStaticMarkup(
			<RichMessage content={fence + 'go\nfmt.Println("ok")\n' + fence} />,
		);
		expect(html).toContain("cw-md-code");
		expect(html).toContain("fmt.Println");
		expect(html).toContain("cw-md-code-language");
	});

	test("preserves ordinary multiline prose as readable paragraphs", () => {
		const html = renderToStaticMarkup(
			<RichMessage content={"Linha um\nlinha dois\n\nOutro parágrafo"} />,
		);
		expect(html).toContain("Linha um");
		expect(html).toContain("linha dois");
		expect(html).toContain("Outro parágrafo");
		expect((html.match(/cw-md-paragraph/g) || []).length).toBe(2);
	});
});
