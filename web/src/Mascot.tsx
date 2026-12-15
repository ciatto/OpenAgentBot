import { type CSSProperties, useEffect, useId, useRef, useState } from "react";
import { type Personality, usePersonality } from "./CompanionContext";
import {
	type MascotIdentity,
	mascotColors,
	mascotForms,
	mascotIdentity,
	type RunState,
} from "./mascot-identity";
import "./mascots.css";
import { observeAttention } from "./mascot-attention";

export type { RunState } from "./mascot-identity";

const bodies: Record<MascotIdentity["form"], string> = {
	gota: "M31 34C42 19 67 20 84 27C103 34 107 55 102 77C98 97 75 103 54 101C30 99 20 82 22 60C22 48 24 41 31 34Z",
	robo: "M40 29H88Q103 29 103 44V84Q103 101 86 101H42Q25 101 25 84V46Q25 29 40 29Z",
	broto:
		"M64 31C84 32 103 49 103 70C103 91 89 104 64 104C39 104 25 91 25 70C25 49 44 32 64 31Z",
	nuvem:
		"M25 52C21 31 47 22 59 35C73 13 102 27 99 47C120 56 111 88 96 91C87 106 69 104 62 99C43 109 22 96 24 84C7 78 9 58 25 52Z",
	estrela:
		"M56 25Q64 8 72 25L80 39L98 42Q115 45 104 60L93 74L95 94Q96 111 79 103L64 95L47 103Q31 111 33 93L35 75L23 60Q13 46 30 42L48 39Z",
	geleia:
		"M24 69C24 43 38 23 64 23C90 23 104 43 104 69V90Q104 105 93 103Q84 102 82 91Q80 106 70 105Q61 105 61 94Q56 108 46 104Q39 101 39 92Q36 105 28 101Q24 98 24 90Z",
	gato: "M25 56L26 26Q27 17 35 22L51 35Q64 31 78 35L94 23Q102 18 103 29L103 60Q113 103 66 104Q19 106 25 56Z",
	orbita: "M105 65A41 41 0 1 1 23 65A41 41 0 1 1 105 65Z",
};

let visibilityObserver: IntersectionObserver | undefined;
function observeVisibility(element: HTMLElement) {
	if (typeof IntersectionObserver === "undefined") return () => {};
	visibilityObserver ??= new IntersectionObserver((entries) => {
		for (const entry of entries)
			(entry.target as HTMLElement).dataset.offscreen = String(
				!entry.isIntersecting,
			);
	});
	visibilityObserver.observe(element);
	return () => visibilityObserver?.unobserve(element);
}

export function Mascot({
	seed = "ciatto",
	state = "idle",
	compact = false,
	alive = true,
	trackAttention = true,
	identity,
	personality,
}: {
	seed?: string;
	state?: RunState;
	compact?: boolean;
	alive?: boolean;
	trackAttention?: boolean;
	identity?: MascotIdentity;
	personality?: string[];
}) {
	const character = identity ?? mascotIdentity(seed);
	const persona = usePersonality(seed, personality);
	const unique = useId().replace(/:/g, "");
	const gradient = `mascot-${unique}`;
	const stage = useRef<HTMLSpanElement>(null);
	const [greeting, setGreeting] = useState(false);
	const [spontaneous, setSpontaneous] = useState<RunState | null>(null);
	const mood: RunState =
		state === "idle" ? (greeting ? "greeting" : spontaneous || "idle") : state;
	const parts = {
		mouth: !["idle", "paused", "listening"].includes(mood),
		arms: [
			"greeting",
			"working",
			"speaking",
			"celebrating",
			"playing",
			"walking",
			"idea",
			"grateful",
			"supportive",
			"confident",
			"handshake",
		].includes(mood),
		feet: ["walking", "playing", "celebrating"].includes(mood),
		ears: [
			"listening",
			"curious",
			"idea",
			"winking",
			"surprised",
			"greeting",
			"error",
		].includes(mood),
	};
	useEffect(() => {
		if (!alive || compact || state !== "idle") return;
		let reset: ReturnType<typeof setTimeout> | undefined;
		const tick = setInterval(
			() => {
				if (
					document.hidden ||
					stage.current?.dataset.offscreen === "true" ||
					window.matchMedia("(prefers-reduced-motion: reduce)").matches
				)
					return;
				const choices: RunState[] =
					persona.style === "playful"
						? ["winking", "smiling", "curious"]
						: persona.style === "focused" || persona.style === "formal"
							? ["focused", "confident"]
							: persona.style === "gentle"
								? ["shy", "smiling"]
								: ["curious", "smiling"];
				setSpontaneous(choices[Math.floor(Math.random() * choices.length)]);
				reset = setTimeout(() => setSpontaneous(null), 2300);
			},
			(24000 + (character.variation % 10000)) / persona.energy,
		);
		return () => {
			clearInterval(tick);
			clearTimeout(reset);
			setSpontaneous(null);
		};
	}, [
		alive,
		compact,
		state,
		persona.style,
		persona.energy,
		character.variation,
	]);
	const phase = (character.variation % 41) / 10;
	const style = {
		"--mascot-color": character.color.base,
		"--mascot-delay": `${-phase}s`,
		"--mascot-breathe": `${(3.8 + phase / 4) / persona.energy}s`,
		"--motion-energy": persona.energy,
		"--mascot-blink": `${4.8 + phase / 2}s`,
		"--mascot-hue": `${(character.variation % 17) - (seed === "ciatto" ? 0 : 8)}deg`,
	} as CSSProperties;

	useEffect(
		() => (stage.current ? observeVisibility(stage.current) : undefined),
		[],
	);
	useEffect(() => {
		if (!greeting) return;
		const timer = window.setTimeout(() => setGreeting(false), 1100);
		return () => window.clearTimeout(timer);
	}, [greeting]);

	useEffect(
		() =>
			alive && trackAttention && stage.current
				? observeAttention(stage.current)
				: undefined,
		[alive, trackAttention],
	);

	return (
		<span
			ref={stage}
			className={`cb-mascot ${compact ? "is-compact" : ""}`}
			style={style}
			data-personality={persona.traits.map((p) => p.id).join(" ")}
			data-temperament={persona.style}
			data-mouth={parts.mouth}
			data-arms={parts.arms}
			data-feet={parts.feet}
			data-ears={parts.ears}
			data-form={character.form}
			data-color={character.color.name}
			data-state={mood}
			data-alive={alive}
			aria-hidden="true"
			onPointerEnter={() => alive && setGreeting(true)}
			onPointerDown={(event) => {
				if (event.pointerType === "touch" && alive && state === "idle")
					setGreeting(true);
			}}
		>
			<svg
				aria-hidden="true"
				viewBox="0 0 128 128"
				fill="none"
				focusable="false"
			>
				<defs>
					<linearGradient
						id={gradient}
						x1="29"
						y1="20"
						x2="97"
						y2="109"
						gradientUnits="userSpaceOnUse"
					>
						<stop stopColor={character.color.light} />
						<stop offset=".48" stopColor={character.color.base} />
						<stop offset="1" stopColor={character.color.dark} />
					</linearGradient>
				</defs>
				<ellipse
					className="cb-mascot-shadow"
					cx="64"
					cy="115"
					rx="28"
					ry="5"
					fill={character.color.base}
				/>
				<g className="cb-mascot-body">
					<g className="cb-mascot-feet" fill={character.color.dark}>
						<ellipse
							className="cb-mascot-foot-left"
							cx="49"
							cy="105"
							rx="9"
							ry="5"
						/>
						<ellipse
							className="cb-mascot-foot-right"
							cx="80"
							cy="105"
							rx="9"
							ry="5"
						/>
					</g>
					{character.form === "robo" && (
						<g className="cb-mascot-antenna">
							<path
								d="M64 30V16"
								stroke={character.color.dark}
								strokeWidth="5"
							/>
							<circle cx="64" cy="13" r="6" fill={character.color.light} />
							<rect
								x="16"
								y="52"
								width="12"
								height="23"
								rx="6"
								fill={character.color.dark}
							/>
							<rect
								x="100"
								y="52"
								width="12"
								height="23"
								rx="6"
								fill={character.color.dark}
							/>
						</g>
					)}
					{character.form === "broto" && (
						<g className="cb-mascot-sprout" fill={character.color.light}>
							<path d="M64 37C39 38 36 25 39 13C58 14 68 20 64 37Z" />
							<path d="M65 33C66 12 80 9 90 13C89 29 80 37 65 33Z" />
						</g>
					)}
					{character.form === "orbita" && (
						<ellipse
							cx="64"
							cy="65"
							rx="53"
							ry="18"
							transform="rotate(-27 64 65)"
							stroke={character.color.light}
							strokeWidth="5"
							opacity=".65"
						/>
					)}
					<path
						className="cb-mascot-hand cb-mascot-hand-left"
						d="M26 75Q12 76 16 88Q21 96 32 88"
						fill={character.color.base}
					/>
					<path
						className="cb-mascot-hand cb-mascot-hand-right"
						d="M101 73Q114 71 114 83Q110 95 99 88"
						fill={character.color.base}
					/>
					<g
						className="cb-mascot-ears"
						fill={character.color.base}
						stroke={character.color.light}
						strokeWidth="1.2"
					>
						<path d="M29 48Q15 16 25 18Q43 23 42 40Z" />
						<path d="M86 40Q87 23 104 18Q114 16 100 49Z" />
					</g>
					<path
						d={
							character.form === "gato"
								? "M25 56C25 36 45 32 64 34C83 32 103 38 103 60Q113 103 66 104Q19 106 25 56Z"
								: bodies[character.form]
						}
						fill={`url(#${gradient})`}
						stroke={character.color.light}
						strokeWidth="1.2"
					/>
					<path
						d="M35 44Q40 33 51 34"
						stroke="white"
						strokeOpacity=".28"
						strokeWidth="4"
						strokeLinecap="round"
					/>
					<g className="cb-mascot-face" fill="#142329">
						<ExpressionFace mood={mood} style={persona.style} />
					</g>
				</g>
				<g className="cb-mascot-thought" fill={character.color.light}>
					<circle cx="105" cy="29" r="3" />
					<circle cx="113" cy="20" r="4" />
					<circle cx="119" cy="8" r="5" />
				</g>
				<g
					className="cb-mascot-sparks"
					stroke={character.color.light}
					strokeWidth="3"
					strokeLinecap="round"
				>
					<path d="M15 33V43M10 38H20" />
					<path d="M110 91V101M105 96H115" />
				</g>
				<path
					className="cb-mascot-zzz"
					d="M96 25H108L96 37H108M109 8H121L109 20H121"
					stroke={character.color.light}
					strokeWidth="3"
					strokeLinecap="round"
					strokeLinejoin="round"
				/>
				<g className="cb-mascot-alert">
					<circle cx="104" cy="28" r="10" fill="#f0b36c" />
					<path
						d="M104 22V29M104 33V34"
						stroke="#302015"
						strokeWidth="2.5"
						strokeLinecap="round"
					/>
				</g>
			</svg>
		</span>
	);
}

export function MascotTeam({
	members,
	compact = false,
}: {
	members: { id: string; state: RunState }[];
	compact?: boolean;
}) {
	return (
		<span
			className={`cb-mascot-team ${compact ? "is-compact" : ""}`}
			aria-hidden="true"
		>
			{members.slice(0, 3).map((member) => (
				<Mascot
					key={member.id}
					seed={member.id}
					state={member.state}
					compact={compact}
				/>
			))}
		</span>
	);
}

export const mascotExpressions: { state: RunState; label: string }[] = [
	{ state: "idle", label: "Repouso" },
	{ state: "smiling", label: "Sorrindo" },
	{ state: "winking", label: "Piscando" },
	{ state: "laughing", label: "Rindo" },
	{ state: "curious", label: "Curioso" },
	{ state: "idea", label: "Tive uma ideia" },
	{ state: "focused", label: "Concentrado" },
	{ state: "confident", label: "Confiante" },
	{ state: "shy", label: "Tímido" },
	{ state: "surprised", label: "Surpreso" },
	{ state: "grateful", label: "Agradecido" },
	{ state: "supportive", label: "Apoiando" },
	{ state: "listening", label: "Atento" },
	{ state: "greeting", label: "Acenando" },
	{ state: "handshake", label: "Apertando a mão" },
	{ state: "thinking", label: "Pensando" },
	{ state: "working", label: "Trabalhando" },
	{ state: "speaking", label: "Respondendo" },
	{ state: "celebrating", label: "Comemorando" },
	{ state: "walking", label: "Caminhando" },
	{ state: "playing", label: "Brincando" },
	{ state: "paused", label: "Descansando" },
	{ state: "error", label: "Precisa de ajuda" },
];

function ExpressionFace({ mood, style }: { mood: RunState; style: string }) {
	const focused =
		["focused", "working", "confident"].includes(mood) ||
		(mood === "idle" && ["focused", "formal"].includes(style));
	const happy = ["laughing", "celebrating", "grateful"].includes(mood);
	const surprised = mood === "surprised";
	const eyes = (side: "left" | "right") => {
		const x = side === "left" ? 50.5 : 75.5;
		const closed =
			happy || mood === "paused" || (mood === "winking" && side === "right");
		if (closed)
			return (
				<path
					key={side}
					className="cb-expression-closed-eye"
					d={
						mood === "paused"
							? `M${x - 5} 62Q${x} 67 ${x + 5} 62`
							: `M${x - 5} 61Q${x} 55 ${x + 5} 61`
					}
					stroke="#142329"
					strokeWidth="3.2"
					strokeLinecap="round"
					fill="none"
				/>
			);
		const half = focused || (mood === "idea" && side === "right");
		return (
			<g key={side}>
				<rect
					className={`cb-mascot-eye cb-mascot-eye-${side}`}
					x={x - (surprised ? 4.5 : 3.5)}
					y={half ? 57 : surprised ? 49 : 52}
					width={surprised ? 9 : 7}
					height={half ? 9 : surprised ? 19 : 15}
					rx="3.5"
				/>
				{["listening", "curious", "idea", "surprised", "error"].includes(
					mood,
				) ? (
					<path
						d={`M${x - 5} ${side === "left" ? 46 : 44}Q${x} ${side === "left" ? 43 : 41} ${x + 5} ${side === "left" ? 46 : 44}`}
						fill="none"
						stroke="#142329"
						strokeWidth="2"
						strokeLinecap="round"
					/>
				) : null}
			</g>
		);
	};
	const mouth = surprised ? (
		<ellipse cx="64" cy="79" rx="4" ry="6" />
	) : happy || mood === "speaking" ? (
		<g>
			<path d="M54 74Q64 78 74 74Q72 89 64 88Q56 87 54 74Z" />
			<path
				d="M59 84Q64 80 69 84"
				stroke="#ec9992"
				strokeWidth="3"
				strokeLinecap="round"
			/>
		</g>
	) : (
		<path
			d={
				mood === "error"
					? "M57 80Q64 74 71 80"
					: focused
						? "M59 78Q65 80 70 77"
						: mood === "idea" || mood === "winking"
							? "M58 78Q68 83 73 73"
							: "M56 75Q64 85 72 75"
			}
			fill="none"
			stroke="#142329"
			strokeWidth="2.7"
			strokeLinecap="round"
		/>
	);
	return (
		<>
			<g className="cb-mascot-eyes">
				{eyes("left")}
				{eyes("right")}
			</g>
			<g className="cb-expression-mouth">{mouth}</g>
			{mood === "shy" ? (
				<g fill="#e8a0a3" opacity=".55">
					<ellipse cx="40" cy="71" rx="6" ry="3" />
					<ellipse cx="87" cy="71" rx="6" ry="3" />
				</g>
			) : null}
		</>
	);
}

export function MascotPreview({
	id,
	name,
	personality,
	catalog,
	onPersonalityChange,
}: {
	id: string;
	name: string;
	personality: string[];
	catalog: Personality[];
	onPersonalityChange: (ids: string[]) => void;
}) {
	const [mood, setMood] = useState<RunState>("idle");
	const persona = usePersonality(id || "ciatto", personality);
	const toggle = (value: string) =>
		onPersonalityChange(
			personality.includes(value)
				? personality.filter((id) => id !== value)
				: [...personality, value].slice(0, 3),
		);
	return (
		<section className="cb-mascot-profile" aria-label="Mascote do bot">
			<Mascot seed={id || "ciatto"} state={mood} personality={personality} />
			<strong>
				{id
					? `O mascote de ${name || "seu bot"}`
					: "Uma nova vida para sua equipe"}
			</strong>
			<p>{persona.traits.map((p) => p.label).join(" + ")}</p>
			{!id ? (
				<div className="cb-mascot-family" aria-hidden="true">
					{[1, 2, 4, 6].map((index) => (
						<Mascot
							key={index}
							identity={{
								form: mascotForms[index],
								color: mascotColors[index],
								variation: index * 7,
							}}
							state="idle"
							personality={personality}
							compact
						/>
					))}
				</div>
			) : null}
			<details className="cb-personality-picker">
				<summary>
					Personalidade{" "}
					<small>
						{personality.length
							? `${personality.length}/3 traços`
							: "Automática"}
					</small>
				</summary>
				<p>
					Combine até três traços. O primeiro define o jeito principal; todos
					influenciam a presença e a comunicação.
				</p>
				<div role="group" aria-label="Traços de personalidade">
					{catalog.map((p) => (
						<button
							type="button"
							key={p.id}
							aria-pressed={personality.includes(p.id)}
							disabled={personality.length >= 3 && !personality.includes(p.id)}
							title={p.description}
							onClick={() => toggle(p.id)}
						>
							{p.label}
						</button>
					))}
				</div>
				<button
					className="cb-personality-reset"
					type="button"
					onClick={() => onPersonalityChange([])}
				>
					Usar personalidade automática
				</button>
			</details>
			<details className="cb-expression-picker" open>
				<summary>
					Expressões e movimentos{" "}
					<small>{mascotExpressions.length} prévias</small>
				</summary>
				<div
					className="cb-mascot-moods"
					role="group"
					aria-label="Prévia das expressões"
				>
					{mascotExpressions.map((item) => (
						<button
							type="button"
							key={item.state}
							aria-pressed={mood === item.state}
							onClick={() => setMood(item.state)}
						>
							{item.label}
						</button>
					))}
				</div>
			</details>
			<p className="cb-mascot-preview-note">
				Prévia visual · boca, braços, pés e orelhinhas aparecem conforme o
				gesto. No workspace, as reações acompanham as tarefas.
			</p>
		</section>
	);
}
