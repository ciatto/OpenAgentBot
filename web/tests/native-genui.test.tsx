import { expect, test } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import {
	extractNativeVisuals,
	NativeGenUI,
	parseNativeVisual,
} from "../src/features/chat/NativeGenUI";
test("native metrics and bars validate and render without executable content", () => {
	const visual = parseNativeVisual(
		JSON.stringify({
			kind: "bars",
			title: "Tarefas",
			items: [
				{ label: "Seg", value: 10 },
				{ label: "Ter", value: 20 },
			],
		}),
	);
	expect(visual).not.toBeNull();
	const html = renderToStaticMarkup(<NativeGenUI visual={visual!} />);
	expect(html).toContain('aria-label="Tarefas"');
	expect(html).toContain("width:50%");
	expect(html).toContain("width:100%");
	expect(
		parseNativeVisual(
			'{"kind":"metrics","title":"Indicadores","items":[{"label":"Total","value":12}]}',
		),
	).not.toBeNull();
	for (const raw of [
		'{"kind":"script","title":"x","items":[]}',
		'{"kind":"bars","title":"x","items":[{"label":"a","value":-1}]}',
		'{"kind":"metrics","title":"x","items":[{"label":"a","value":{}}]}',
	])
		expect(parseNativeVisual(raw)).toBeNull();
});
test("invalid block remains readable as text and valid block becomes native visual", () => {
	const fence = String.fromCharCode(96).repeat(3);
	const raw =
		"Resumo\n" +
		fence +
		"ciatto-ui\n" +
		JSON.stringify({
			kind: "metrics",
			title: "Indicadores",
			items: [{ label: "Total", value: 12 }],
		}) +
		"\n" +
		fence;
	const result = extractNativeVisuals(raw);
	expect(result.text).toBe("Resumo");
	expect(result.visuals.length).toBe(1);
	expect(
		extractNativeVisuals(fence + "ciatto-ui\ninvalid\n" + fence).text,
	).toContain("invalid");
});

test("native line charts and interleaved text preserve message order", () => {
	const fence = String.fromCharCode(96).repeat(3);
	const block =
		fence +
		"ciatto-ui\n" +
		JSON.stringify({
			kind: "line",
			title: "Evolução",
			items: [
				{ label: "Jan", value: -3 },
				{ label: "Fev", value: 12 },
			],
		}) +
		"\n" +
		fence;
	const result = extractNativeVisuals("Antes\n" + block + "\nDepois");
	expect(result.parts.map((p) => p.kind)).toEqual(["text", "visual", "text"]);
	expect(result.visuals[0].kind).toBe("line");
	const html = renderToStaticMarkup(<NativeGenUI visual={result.visuals[0]} />);
	expect(html).toContain("polyline");
	expect(html).toContain("Jan");
	expect(html).toContain("-3");
	expect(
		extractNativeVisuals(fence + "txt\n" + block + "\n" + fence).visuals.length,
	).toBe(0);
});

test("line chart rejects strings and nonfinite or oversized values", () => {
	for (const value of ["12", "texto", null, 1e16]) {
		expect(
			parseNativeVisual(
				JSON.stringify({
					kind: "line",
					title: "Teste",
					items: [{ label: "Jan", value }],
				}),
			),
		).toBeNull();
	}
	expect(
		parseNativeVisual(
			'{"kind":"line","title":"Teste","items":[{"label":"Jan","value":1e999}]}',
		),
	).toBeNull();
});

test("pie, process flow and bounded interactive choices render natively", () => {
	const pie = parseNativeVisual(
		JSON.stringify({
			kind: "pie",
			title: "Receita",
			items: [
				{ label: "Produto", value: 75 },
				{ label: "Serviço", value: 25 },
			],
		}),
	);
	expect(pie).not.toBeNull();
	const html = renderToStaticMarkup(<NativeGenUI visual={pie!} />);
	expect(html).toContain("stroke-dasharray");
	expect(html).toContain("75%");
	expect(
		parseNativeVisual(
			'{"kind":"pie","title":"Vazio","items":[{"label":"A","value":0}]}',
		),
	).toBeNull();
	for (const kind of ["flow", "choices"]) {
		const visual = parseNativeVisual(
			JSON.stringify({
				kind,
				title: "Teste",
				items: [{ label: "Etapa A", value: "Descrição A" }],
			}),
		);
		expect(visual).not.toBeNull();
		const output = renderToStaticMarkup(<NativeGenUI visual={visual!} />);
		expect(output).toContain("Etapa A");
		expect(output).toContain(
			kind === "flow" ? "v2-native-flow" : 'aria-pressed="false"',
		);
	}
	expect(
		parseNativeVisual(
			'{"kind":"password","title":"Senha","items":[{"label":"Senha","value":"Teste"}]}',
		),
	).toBeNull();
});

test("vertical columns and local calculators are bounded native components", () => {
	const items = [
		{ label: "Quantidade", value: 10 },
		{ label: "Preço", value: 20 },
	];
	const columns = parseNativeVisual(
		JSON.stringify({ kind: "columns", title: "Colunas", items }),
	);
	expect(columns).not.toBeNull();
	expect(renderToStaticMarkup(<NativeGenUI visual={columns!} />)).toContain(
		"height:50%",
	);
	const calc = parseNativeVisual(
		JSON.stringify({ kind: "calculator", title: "Simulação", items }),
	);
	expect(calc).not.toBeNull();
	const html = renderToStaticMarkup(<NativeGenUI visual={calc!} />);
	expect(html).toContain("Resultado (multiplicação)");
	expect(html).toContain(">200</strong>");
	for (const invalid of [
		[items[0]],
		[...items, items[0]],
		[{ label: "A", value: 1e10 }, items[0]],
	])
		expect(
			parseNativeVisual(
				JSON.stringify({
					kind: "calculator",
					title: "Inválido",
					items: invalid,
				}),
			),
		).toBeNull();
});
