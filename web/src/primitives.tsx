import { Fragment, type ReactNode } from "react";

export type { RunState } from "./Mascot";
export { Mascot, MascotPreview, MascotTeam } from "./Mascot";

export function timeLabel(iso: string) {
	try {
		return new Intl.DateTimeFormat("pt-BR", {
			hour: "2-digit",
			minute: "2-digit",
		}).format(new Date(iso));
	} catch {
		return "";
	}
}

// Links are rendered only for absolute http(s) URLs; everything else stays
// literal text, so model output can never inject javascript:, data: or
// relative navigation.
export function safeLinkHref(raw: string): string | null {
	try {
		const url = new URL(raw.trim());
		if (
			(url.protocol !== "https:" && url.protocol !== "http:") ||
			url.username ||
			url.password
		)
			return null;
		return url.toString();
	} catch {
		return null;
	}
}

// Images are rendered only from the Bot's own authenticated, signed asset route.
export function safeAssetSrc(raw: string): string | null {
	const value = raw.trim();
	return /^\/api\/assets\/[A-Za-z0-9_-]{1,128}\?sig=[A-Za-z0-9_-]{16,128}$/.test(
		value,
	)
		? value
		: null;
}

function renderInlineMarkdown(text: string): ReactNode[] {
	return text
		.split(
			/(\*\*[^*]+\*\*|\x60[^\x60]+\x60|\[[^\]\n]{1,300}\]\([^)\s]{1,2048}\)|https?:\/\/[^\s<>()]{3,2048})/g,
		)
		.filter(Boolean)
		.map((part, index) => {
			if (part.startsWith("**") && part.endsWith("**")) {
				return <strong key={index}>{part.slice(2, -2)}</strong>;
			}
			if (
				part.charCodeAt(0) === 96 &&
				part.charCodeAt(part.length - 1) === 96
			) {
				return <code key={index}>{part.slice(1, -1)}</code>;
			}
			const link = /^\[([^\]]+)\]\(([^)\s]+)\)$/.exec(part);
			if (link) {
				const href = safeLinkHref(link[2]);
				return href ? (
					<a
						key={index}
						className="cw-md-link"
						href={href}
						target="_blank"
						rel="noopener noreferrer nofollow"
					>
						{link[1]}
					</a>
				) : (
					<Fragment key={index}>{link[1]}</Fragment>
				);
			}
			if (/^https?:\/\//.test(part)) {
				const trimmed = part.replace(/[.,;:!?]+$/, "");
				const href = safeLinkHref(trimmed);
				if (href) {
					return (
						<Fragment key={index}>
							<a
								className="cw-md-link"
								href={href}
								target="_blank"
								rel="noopener noreferrer nofollow"
							>
								{trimmed}
							</a>
							{part.slice(trimmed.length)}
						</Fragment>
					);
				}
			}
			return <Fragment key={index}>{part}</Fragment>;
		});
}

function imageLine(line: string): { alt: string; src: string } | null {
	const match = /^!\[([^\]\n]{0,200})\]\(([^)\s]+)\)$/.exec(line.trim());
	if (!match) return null;
	const src = safeAssetSrc(match[2]);
	return src ? { alt: match[1], src } : null;
}

function tableCells(line: string): string[] {
	return line
		.trim()
		.replace(/^\|/, "")
		.replace(/\|$/, "")
		.split("|")
		.map((cell) => cell.trim());
}

function isTableSeparator(line: string): boolean {
	const cells = tableCells(line);
	return cells.length > 1 && cells.every((cell) => /^:?-{3,}:?$/.test(cell));
}

function isBullet(line: string): boolean {
	return /^\s*[-*]\s+\S/.test(line);
}

function isNumbered(line: string): boolean {
	return /^\s*\d+[.)]\s+\S/.test(line);
}

function stripListMarker(line: string): string {
	return line.replace(/^\s*(?:[-*]|\d+[.)])\s+/, "");
}

function heading(line: string): { level: number; text: string } | null {
	const match = /^(#{1,4})\s+(.+)$/.exec(line.trim());
	return match ? { level: match[1].length, text: match[2] } : null;
}

function renderHeading(level: number, text: string, key: string) {
	const children = renderInlineMarkdown(text);
	if (level <= 1)
		return (
			<h3 className="cw-md-heading" key={key}>
				{children}
			</h3>
		);
	if (level === 2)
		return (
			<h4 className="cw-md-heading" key={key}>
				{children}
			</h4>
		);
	return (
		<h5 className="cw-md-heading" key={key}>
			{children}
		</h5>
	);
}

export function RichMessage({ content }: { content: string }) {
	const lines = content.replace(/\r\n/g, "\n").split("\n");
	const blocks: ReactNode[] = [];
	const fence = String.fromCharCode(96).repeat(3);
	let index = 0;

	while (index < lines.length) {
		const line = lines[index];

		if (!line.trim()) {
			index++;
			continue;
		}

		if (line.trim().startsWith(fence)) {
			const language = line.trim().slice(3).trim();
			const code: string[] = [];
			const key = "code-" + index;
			index++;
			while (index < lines.length && !lines[index].trim().startsWith(fence)) {
				code.push(lines[index]);
				index++;
			}
			if (index < lines.length) index++;
			blocks.push(
				<pre className="cw-md-code" key={key}>
					{language ? (
						<span className="cw-md-code-language">{language}</span>
					) : null}
					<code>{code.join("\n")}</code>
				</pre>,
			);
			continue;
		}

		const image = imageLine(line);
		if (image) {
			blocks.push(
				<figure className="cw-md-figure" key={"img-" + index}>
					<a href={image.src} target="_blank" rel="noopener noreferrer">
						<img
							className="cw-md-image"
							src={image.src}
							alt={image.alt || "Imagem gerada"}
							loading="lazy"
						/>
					</a>
					{image.alt ? <figcaption>{image.alt}</figcaption> : null}
				</figure>,
			);
			index++;
			continue;
		}

		const title = heading(line);
		if (title) {
			blocks.push(renderHeading(title.level, title.text, "heading-" + index));
			index++;
			continue;
		}

		if (
			line.includes("|") &&
			index + 1 < lines.length &&
			lines[index + 1].includes("|") &&
			isTableSeparator(lines[index + 1])
		) {
			const headers = tableCells(line);
			const rows: string[][] = [];
			const key = "table-" + index;
			index += 2;
			while (
				index < lines.length &&
				lines[index].trim() &&
				lines[index].includes("|")
			) {
				rows.push(tableCells(lines[index]));
				index++;
			}
			blocks.push(
				<div className="cw-md-table-wrap" key={key}>
					<table className="cw-md-table">
						<thead>
							<tr>
								{headers.map((cell, cellIndex) => (
									<th key={cellIndex}>{renderInlineMarkdown(cell)}</th>
								))}
							</tr>
						</thead>
						<tbody>
							{rows.map((row, rowIndex) => (
								<tr key={rowIndex}>
									{headers.map((_, cellIndex) => (
										<td key={cellIndex}>
											{renderInlineMarkdown(row[cellIndex] ?? "")}
										</td>
									))}
								</tr>
							))}
						</tbody>
					</table>
				</div>,
			);
			continue;
		}

		if (isBullet(line) || isNumbered(line)) {
			const ordered = isNumbered(line);
			const key = (ordered ? "ol-" : "ul-") + index;
			const items: string[] = [];
			while (
				index < lines.length &&
				(ordered ? isNumbered(lines[index]) : isBullet(lines[index]))
			) {
				items.push(stripListMarker(lines[index]));
				index++;
			}
			const children = items.map((item, itemIndex) => (
				<li key={itemIndex}>{renderInlineMarkdown(item)}</li>
			));
			blocks.push(
				ordered ? (
					<ol className="cw-md-list" key={key}>
						{children}
					</ol>
				) : (
					<ul className="cw-md-list" key={key}>
						{children}
					</ul>
				),
			);
			continue;
		}

		const paragraph: string[] = [line];
		const key = "p-" + index;
		index++;
		while (
			index < lines.length &&
			lines[index].trim() &&
			!lines[index].trim().startsWith(fence) &&
			!heading(lines[index]) &&
			!imageLine(lines[index]) &&
			!isBullet(lines[index]) &&
			!isNumbered(lines[index]) &&
			!(
				lines[index].includes("|") &&
				index + 1 < lines.length &&
				isTableSeparator(lines[index + 1])
			)
		) {
			paragraph.push(lines[index]);
			index++;
		}
		blocks.push(
			<p className="cw-md-paragraph" key={key}>
				{paragraph.map((paragraphLine, lineIndex) => (
					<Fragment key={lineIndex}>
						{renderInlineMarkdown(paragraphLine)}
						{lineIndex < paragraph.length - 1 ? <br /> : null}
					</Fragment>
				))}
			</p>,
		);
	}

	return <>{blocks}</>;
}
