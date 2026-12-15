import { useState } from "react";
type Metric = { label: string; value: string | number };
type Bar = { label: string; value: number };
export type NativeVisual =
	| { kind: "metrics"; title: string; items: Metric[] }
	| { kind: "bars"; title: string; items: Bar[] }
	| { kind: "columns"; title: string; items: Bar[] }
	| { kind: "calculator"; title: string; items: Bar[] }
	| { kind: "line"; title: string; items: Bar[] }
	| { kind: "pie"; title: string; items: Bar[] }
	| { kind: "flow"; title: string; items: { label: string; value: string }[] }
	| {
			kind: "choices";
			title: string;
			items: { label: string; value: string }[];
	  };

function record(value: unknown): value is Record<string, unknown> {
	return typeof value === "object" && value !== null && !Array.isArray(value);
}
function label(value: unknown, limit: number): value is string {
	return (
		typeof value === "string" &&
		value.trim().length > 0 &&
		value.length <= limit
	);
}
export function parseNativeVisual(raw: string): NativeVisual | null {
	if (raw.length > 12000) return null;
	try {
		const input: unknown = JSON.parse(raw);
		if (
			!record(input) ||
			!label(input.title, 100) ||
			!Array.isArray(input.items)
		)
			return null;
		if (
			input.kind !== "metrics" &&
			input.kind !== "bars" &&
			input.kind !== "columns" &&
			input.kind !== "calculator" &&
			input.kind !== "line" &&
			input.kind !== "pie" &&
			input.kind !== "flow" &&
			input.kind !== "choices"
		)
			return null;
		const kind = input.kind;
		if (
			!input.items.length ||
			input.items.length >
				(kind === "metrics" || kind === "choices" || kind === "flow" ? 6 : 12)
		)
			return null;
		if (kind === "calculator" && input.items.length !== 2) return null;
		const items: Metric[] = [];
		for (const item of input.items) {
			if (!record(item) || !label(item.label, 80)) return null;
			const value = item.value;
			const numeric =
				typeof value === "number" &&
				Number.isFinite(value) &&
				Math.abs(value) <= 1e15;
			if (
				kind === "choices" || kind === "flow"
					? !label(value, 100)
					: kind !== "metrics"
						? !numeric || (kind !== "line" && (value as number) < 0)
						: !numeric && !label(value, 100)
			)
				return null;
			items.push({ label: item.label, value: value as string | number });
		}
		if (kind === "calculator" && items.some((item) => Number(item.value) > 1e9))
			return null;
		if (kind === "pie" && !items.some((item) => Number(item.value) > 0))
			return null;
		if (kind === "flow" || kind === "choices")
			return {
				kind,
				title: input.title,
				items: items as { label: string; value: string }[],
			};
		return kind === "metrics"
			? { kind, title: input.title, items }
			: { kind, title: input.title, items: items as Bar[] };
	} catch {
		return null;
	}
}
type VisualPart =
	| { kind: "text"; text: string }
	| { kind: "visual"; visual: NativeVisual };
export function extractNativeVisuals(content: string) {
	const parts: VisualPart[] = [];
	const visuals: NativeVisual[] = [];
	const lines = content.split(/\r?\n/);
	const fence = String.fromCharCode(96).repeat(3);
	let buffer: string[] = [];
	const flush = () => {
		const text = buffer.join("\n").trim();
		if (text) parts.push({ kind: "text", text });
		buffer = [];
	};
	for (let i = 0; i < lines.length; i++) {
		const start = lines[i].trim();
		if (!start.startsWith(fence)) {
			buffer.push(lines[i]);
			continue;
		}
		let end = i + 1;
		while (end < lines.length && lines[end].trim() !== fence) end++;
		if (end === lines.length) {
			for (const line of lines.slice(i)) buffer.push(line);
			break;
		}
		const visual =
			start === fence + "ciatto-ui" && visuals.length < 8
				? parseNativeVisual(lines.slice(i + 1, end).join("\n"))
				: null;
		if (visual) {
			flush();
			visuals.push(visual);
			parts.push({ kind: "visual", visual });
		} else {
			for (const line of lines.slice(i, end + 1)) buffer.push(line);
		}
		i = end;
	}
	flush();
	return {
		parts,
		visuals,
		text: parts
			.flatMap((part) => (part.kind === "text" ? [part.text] : []))
			.join("\n\n"),
	};
}
function LineVisual({ items }: { items: Bar[] }) {
	const min = Math.min(...items.map((item) => item.value), 0);
	const max = Math.max(...items.map((item) => item.value), 0);
	const range = max - min || 1;
	const points = items.map((item, i) => ({
		x: items.length === 1 ? 150 : 16 + (i * 268) / (items.length - 1),
		y: 12 + ((max - item.value) * 96) / range,
	}));
	return (
		<>
			<svg viewBox="0 0 300 120" className="v2-native-line" aria-hidden="true">
				{[12, 44, 76, 108].map((y) => (
					<path
						key={y}
						d={"M16 " + y + " H284"}
						stroke="var(--v2-border)"
						fill="none"
					/>
				))}
				<polyline
					points={points.map((p) => p.x + "," + p.y).join(" ")}
					fill="none"
					stroke="currentColor"
					strokeWidth="2.5"
					strokeLinecap="round"
					strokeLinejoin="round"
				/>
				{points.map((p, i) => (
					<circle key={i} cx={p.x} cy={p.y} r="3" fill="currentColor" />
				))}
			</svg>
			<dl className="v2-native-line-values">
				{items.map((item, i) => (
					<div key={i}>
						<dt>{item.label}</dt>
						<dd>{item.value.toLocaleString("pt-BR")}</dd>
					</div>
				))}
			</dl>
		</>
	);
}
const chartColors = [
	"#477cce",
	"#43976b",
	"#c28a42",
	"#9377cc",
	"#cc6e63",
	"#459ca7",
	"#9d9d9d",
	"#be679c",
	"#829c43",
	"#6075b9",
	"#ab8b70",
	"#609b91",
];
function PieVisual({ items }: { items: Bar[] }) {
	const total = items.reduce((sum, item) => sum + item.value, 0);
	let offset = 0;
	const segments = items.map((item, i) => {
		const share = (item.value / total) * 100;
		const segment = { ...item, share, offset, color: chartColors[i] };
		offset += share;
		return segment;
	});
	return (
		<div className="v2-native-pie">
			<svg viewBox="0 0 180 180" aria-hidden="true">
				{segments.map(
					(item, i) =>
						item.share > 0 && (
							<circle
								key={i}
								cx="90"
								cy="90"
								r="65"
								fill="none"
								stroke={item.color}
								strokeWidth="31"
								pathLength="100"
								strokeDasharray={item.share + " " + (100 - item.share)}
								strokeDashoffset={-item.offset}
								transform="rotate(-90 90 90)"
							/>
						),
				)}
			</svg>
			<dl>
				{segments.map((item, i) => (
					<div key={i}>
						<dt>
							<i style={{ background: item.color }} aria-hidden="true" />
							{item.label}
						</dt>
						<dd>
							{item.share.toLocaleString("pt-BR", { maximumFractionDigits: 1 })}
							% · {item.value.toLocaleString("pt-BR")}
						</dd>
					</div>
				))}
			</dl>
		</div>
	);
}
function ChoiceVisual({
	items,
}: {
	items: { label: string; value: string }[];
}) {
	const [selected, setSelected] = useState<number[]>([]);
	return (
		<div className="v2-native-choices">
			<p>
				Selecione opções para comparar. A seleção fica apenas nesta interface.
			</p>
			{items.map((item, i) => (
				<button
					type="button"
					className="v2-native-choice"
					key={i}
					aria-pressed={selected.includes(i)}
					onClick={() =>
						setSelected((previous) =>
							previous.includes(i)
								? previous.filter((n) => n !== i)
								: [...previous, i],
						)
					}
				>
					<strong>{item.label}</strong>
					<span>{item.value}</span>
				</button>
			))}
			<p role="status">
				{selected.length} de {items.length} selecionadas
			</p>
			{selected.length > 0 && (
				<div className="v2-native-selection">
					<strong>Seleção atual</strong>
					<ul>
						{selected.map((i) => (
							<li key={i}>{items[i].label}</li>
						))}
					</ul>
				</div>
			)}
		</div>
	);
}
function ColumnsVisual({ items }: { items: Bar[] }) {
	const max = Math.max(0, ...items.map((i) => i.value)) || 1;
	const fmt = (n: number) =>
		n.toLocaleString("pt-BR", { maximumFractionDigits: 4 });
	return (
		<div className="v2-native-column-chart">
			<div className="v2-native-column-axis" aria-hidden="true">
				{[1, 0.75, 0.5, 0.25, 0].map((f) => (
					<span key={f}>{fmt(max * f)}</span>
				))}
			</div>
			<div className="v2-native-column-scroll">
				<div
					className="v2-native-column-plot"
					style={{ minWidth: Math.max(200, items.length * 44) }}
				>
					{items.map((item, i) => (
						<div className="v2-native-column-item" key={i}>
							<div className="v2-native-column-bar-area">
								<div
									className="v2-native-column-bar"
									style={{ height: (100 * item.value) / max + "%" }}
									title={item.label + ": " + fmt(item.value)}
								/>
							</div>
							<strong>{fmt(item.value)}</strong>
							<span>{item.label}</span>
						</div>
					))}
				</div>
			</div>
		</div>
	);
}
function CalculatorVisual({ items }: { items: Bar[] }) {
	const [values, setValues] = useState(items.map((i) => String(i.value)));
	const valid = values.every(
		(v) =>
			v.trim() !== "" &&
			Number.isFinite(Number(v)) &&
			Number(v) >= 0 &&
			Number(v) <= 1e9,
	);
	const result = valid ? Number(values[0]) * Number(values[1]) : null;
	return (
		<div className="v2-native-calculator">
			<p>
				Simulação local. Altere os valores para calcular o produto; nenhum dado
				é enviado.
			</p>
			<div className="v2-native-calculator-fields">
				{items.map((item, i) => (
					<label key={i}>
						<span>{item.label}</span>
						<input
							type="number"
							min="0"
							max="1000000000"
							step="any"
							className="v2-input"
							value={values[i]}
							onChange={(e) =>
								setValues((previous) =>
									previous.map((v, j) => (i === j ? e.target.value : v)),
								)
							}
						/>
					</label>
				))}
			</div>
			<div className="v2-native-calculator-result" role="status">
				<span>Resultado (multiplicação)</span>
				<strong>
					{result === null
						? "Valores inválidos"
						: result.toLocaleString("pt-BR", { maximumFractionDigits: 4 })}
				</strong>
			</div>
		</div>
	);
}
export function NativeGenUI({ visual }: { visual: NativeVisual }) {
	const format = (v: string | number) =>
		typeof v === "number"
			? v.toLocaleString("pt-BR", { maximumFractionDigits: 4 })
			: v;
	const max =
		visual.kind === "bars"
			? Math.max(0, ...visual.items.map((item) => item.value))
			: 0;
	return (
		<section className="v2-native-visual" aria-label={visual.title}>
			<strong>{visual.title}</strong>
			{visual.kind === "metrics" ? (
				<dl className="v2-native-metrics">
					{visual.items.map((item, i) => (
						<div key={i}>
							<dt>{item.label}</dt>
							<dd>{format(item.value)}</dd>
						</div>
					))}
				</dl>
			) : visual.kind === "columns" ? (
				<ColumnsVisual items={visual.items} />
			) : visual.kind === "calculator" ? (
				<CalculatorVisual items={visual.items} />
			) : visual.kind === "line" ? (
				<LineVisual items={visual.items} />
			) : visual.kind === "pie" ? (
				<PieVisual items={visual.items} />
			) : visual.kind === "flow" ? (
				<ol className="v2-native-flow">
					{visual.items.map((item, i) => (
						<li key={i}>
							<span className="v2-native-step">{i + 1}</span>
							<div>
								<strong>{item.label}</strong>
								<p>{item.value}</p>
							</div>
						</li>
					))}
				</ol>
			) : visual.kind === "choices" ? (
				<ChoiceVisual items={visual.items} />
			) : (
				<div className="v2-native-bars">
					{visual.items.map((item, i) => (
						<div key={i} className="v2-native-bar">
							<span>{item.label}</span>
							<strong>{format(item.value)}</strong>
							<div className="v2-native-track" aria-hidden="true">
								<div
									style={{ width: (max ? (item.value / max) * 100 : 0) + "%" }}
								/>
							</div>
						</div>
					))}
				</div>
			)}
		</section>
	);
}
