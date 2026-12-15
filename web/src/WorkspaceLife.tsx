import { type CSSProperties, useEffect, useRef, useState } from "react";
import { Mascot, type RunState } from "./Mascot";
import "./workspace-life.css";
import type { TeamCompletion } from "./team-activity";

type LifeBot = {
	personality?: string[];
	id: string;
	name: string;
	state: RunState;
};
export type MascotHandoff = { id: string; from: string; to: string };
type Scene = {
	kind: "walk" | "play" | "party" | "greet" | "handoff";
	members: LifeBot[];
	serial: number;
	message?: string;
	direction: number;
};

// A local visual companion layer; it cannot dispatch work or change permissions.
export function WorkspaceLife({
	bots,
	completion,
	enabled,
	blocked,
	channel,
	handoff,
}: {
	bots: LifeBot[];
	completion: TeamCompletion | null;
	enabled: boolean;
	blocked: boolean;
	channel: string;
	handoff: MascotHandoff | null;
}) {
	const [scene, setScene] = useState<Scene | null>(null);
	const [exchange, setExchange] = useState<
		"arriving" | "talking-a" | "talking-b" | "handshake" | "leaving"
	>("arriving");
	const [visible, setVisible] = useState(true);
	const [reduced, setReduced] = useState(false);
	const [welcome, setWelcome] = useState(0);
	const latest = useRef(bots);
	latest.current = bots;
	const awaySince = useRef<number | null>(null);
	const seenWelcome = useRef(0);
	const seenCompletion = useRef<string | null>(null);
	const seenHandoff = useRef<string | null>(null);
	const shown = useRef<Scene | null>(null);
	const pending = useRef<Scene[]>([]);
	const show = (next: Scene | null) => {
		shown.current = next;
		setScene(next);
	};
	const present = (next: Scene) => {
		if (shown.current?.kind === "handoff") {
			if (next.kind === "party")
				pending.current = pending.current.filter(
					(item) => item.kind !== "party",
				);
			pending.current = [...pending.current, next].slice(-4);
			return;
		}
		show(next);
	};
	const allowed = enabled && !blocked && visible && !reduced;

	useEffect(() => {
		const media = window.matchMedia("(prefers-reduced-motion: reduce)");
		const syncMotion = () => setReduced(media.matches);
		const syncVisibility = () => {
			const now = Date.now();
			if (document.hidden) awaySince.current = now;
			else if (awaySince.current !== null) {
				if (now - awaySince.current >= 60000) setWelcome((value) => value + 1);
				awaySince.current = null;
			}
			setVisible(!document.hidden);
		};
		syncMotion();
		syncVisibility();
		media.addEventListener("change", syncMotion);
		document.addEventListener("visibilitychange", syncVisibility);
		return () => {
			media.removeEventListener("change", syncMotion);
			document.removeEventListener("visibilitychange", syncVisibility);
		};
	}, []);

	useEffect(() => {
		if (!allowed) {
			pending.current = [];
			show(null);
			return;
		}
		pending.current = [];
		show(null);
		let timer: ReturnType<typeof setTimeout>;
		const wander = () => {
			const available = latest.current.filter((b) => b.state === "idle");
			if (available.length) {
				const member = available[Math.floor(Math.random() * available.length)];
				const members = [member];
				const kind = Math.random() > 0.35 ? "walk" : "play";
				if (
					!shown.current ||
					!["party", "handoff", "greet"].includes(shown.current.kind)
				)
					show({
						kind,
						members,
						serial: Date.now(),
						direction: Math.random() > 0.5 ? 1 : -1,
					});
			}
			timer = setTimeout(wander, 62000 + Math.random() * 34000);
		};
		timer = setTimeout(wander, 18000 + Math.random() * 12000);
		return () => clearTimeout(timer);
	}, [allowed, channel]);

	useEffect(() => {
		if (!completion || seenCompletion.current === completion.id) return;
		seenCompletion.current = completion.id;
		if (!allowed) return;
		const winners = latest.current.filter(
			(b) => completion.members.includes(b.id) && b.state !== "paused",
		);
		if (!winners.length) return;
		present({
			kind: "party",
			members: winners.slice(0, 4),
			serial: Date.now(),
			message:
				winners.length > 1
					? "Trabalho concluído. Boa, equipe."
					: `${winners[0].name} concluiu o trabalho.`,
			direction: 1,
		});
	}, [allowed, completion]);

	useEffect(() => {
		if (!handoff || seenHandoff.current === handoff.id) return;
		seenHandoff.current = handoff.id;
		if (!allowed) return;
		const from = latest.current.find((b) => b.id === handoff.from);
		const to = latest.current.find((b) => b.id === handoff.to);
		if (
			!from ||
			!to ||
			from.id === to.id ||
			from.state === "paused" ||
			to.state === "paused"
		)
			return;
		present({
			kind: "handoff",
			members: [from, to],
			serial: Date.now(),
			message: `${from.name} ↔ ${to.name}`,
			direction: 1,
		});
	}, [allowed, handoff]);

	useEffect(() => {
		if (!allowed || welcome === seenWelcome.current) return;
		seenWelcome.current = welcome;
		const available = latest.current
			.filter((b) => b.state === "idle")
			.slice(0, 1);
		if (available.length)
			present({
				kind: "greet",
				members: available,
				serial: Date.now(),
				message: "Bom ter você de volta.",
				direction: 1,
			});
	}, [welcome, allowed]);

	useEffect(() => {
		if (!scene) return;
		const duration = {
			walk: 12500,
			play: 6200,
			party: 6500,
			greet: 5700,
			handoff: 7600,
		}[scene.kind];
		const timer = setTimeout(
			() => show(pending.current.shift() || null),
			duration,
		);
		return () => clearTimeout(timer);
	}, [scene]);

	useEffect(() => {
		if (scene?.kind !== "handoff") return;
		setExchange("arriving");
		const stages: [number, typeof exchange][] = [
			[1100, "talking-a"],
			[2500, "talking-b"],
			[4000, "handshake"],
			[5900, "leaving"],
		];
		const timers = stages.map(([ms, value]) =>
			setTimeout(() => setExchange(value), ms),
		);
		return () => timers.forEach(clearTimeout);
	}, [scene]);

	if (!allowed || !scene) return null;
	return (
		<div
			className={`cb-life-scene is-${scene.kind}`}
			aria-hidden="true"
			data-direction={scene.direction}
			data-exchange={scene.kind === "handoff" ? exchange : undefined}
			key={scene.serial}
		>
			<div className="cb-life-floor" />
			{scene.message ? (
				<span className="cb-life-bubble">{scene.message}</span>
			) : null}
			<div className="cb-life-cast">
				{scene.members.map((member, index) => (
					<div
						className="cb-life-actor"
						key={member.id}
						style={
							{
								"--cast-index": index,
								"--cast-delay": `${index * 0.16}s`,
								"--cast-from": `${index % 2 === 0 ? -1 : 1}`,
							} as CSSProperties
						}
					>
						<Mascot
							seed={member.id}
							state={
								scene.kind === "walk"
									? "walking"
									: scene.kind === "play"
										? "playing"
										: scene.kind === "party"
											? "celebrating"
											: scene.kind === "handoff"
												? exchange === "handshake"
													? "handshake"
													: exchange === "arriving" || exchange === "leaving"
														? "walking"
														: exchange ===
																(index === 0 ? "talking-a" : "talking-b")
															? "speaking"
															: "listening"
												: "greeting"
							}
						/>
						<span className="cb-life-name">{member.name}</span>
					</div>
				))}
				{scene.kind === "handoff" && exchange === "handshake" ? (
					<span className="cb-life-handshake-glow" />
				) : null}
			</div>
			{scene.kind === "party" ? (
				<div className="cb-life-confetti">
					{Array.from({ length: 7 }, (_, i) => (
						<i
							key={i}
							style={
								{
									"--piece": i,
									"--piece-x": `${20 + i * 9}%`,
									"--piece-color": ["#9abbad", "#b8b0c9", "#c8b995", "#a6becb"][
										i % 4
									],
								} as CSSProperties
							}
						/>
					))}
				</div>
			) : null}
		</div>
	);
}
