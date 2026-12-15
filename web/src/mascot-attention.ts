// One shared, frame-coalesced listener for all visible companions. Drafts stay local.
const companions = new Set<HTMLElement>();
let dispose: (() => void) | undefined;

export function observeAttention(element: HTMLElement) {
	companions.add(element);
	if (!dispose) {
		let pointer: { x: number; y: number } | null = null;
		let frame = 0;
		const media = window.matchMedia("(prefers-reduced-motion: reduce)");
		const paint = () => {
			frame = 0;
			const field =
				document.activeElement instanceof HTMLTextAreaElement &&
				document.activeElement.matches(".cw-composer textarea")
					? document.activeElement
					: null;
			const textBox = field?.value.trim()
				? field.getBoundingClientRect()
				: null;
			const updates = [...companions].map((node) => {
				const eligible =
					!document.hidden &&
					!media.matches &&
					node.dataset.offscreen !== "true" &&
					!node.closest(".cb-life-scene") &&
					[
						"idle",
						"listening",
						"greeting",
						"curious",
						"smiling",
						"winking",
						"shy",
						"focused",
						"confident",
					].includes(node.dataset.state || "");
				const typing =
					eligible && node.dataset.state === "listening" && textBox;
				const target = typing
					? {
							x: typing.left + typing.width * 0.5,
							y: typing.top + typing.height * 0.5,
						}
					: eligible
						? pointer
						: null;
				if (!target) return { node, x: 0, y: 0, attention: "" };
				const box = node.getBoundingClientRect();
				if (!box.width || !box.height)
					return { node, x: 0, y: 0, attention: "" };
				const dx = target.x - (box.left + box.width / 2),
					dy = target.y - (box.top + box.height / 2);
				const distance = Math.max(110, Math.hypot(dx, dy));
				return {
					node,
					x: (dx / distance) * 5.5,
					y: (dy / distance) * 4.5,
					attention: typing ? "typing" : "pointer",
				};
			});
			for (const { node, x, y, attention } of updates) {
				node.style.setProperty("--mascot-look-x", `${x.toFixed(2)}px`);
				node.style.setProperty("--mascot-look-y", `${y.toFixed(2)}px`);
				node.dataset.attention = attention;
			}
		};
		const schedule = () => {
			if (!frame) frame = requestAnimationFrame(paint);
		};
		const move = (event: PointerEvent) => {
			if (event.pointerType === "touch") return;
			pointer = { x: event.clientX, y: event.clientY };
			schedule();
		};
		const leave = () => {
			pointer = null;
			schedule();
		};
		document.addEventListener("pointermove", move, { passive: true });
		document.documentElement.addEventListener("pointerleave", leave);
		window.addEventListener("blur", leave);
		const events = [
			"input",
			"focusin",
			"focusout",
			"selectionchange",
			"visibilitychange",
			"scroll",
		] as const;
		for (const event of events)
			document.addEventListener(event, schedule, {
				passive: true,
				capture: true,
			});
		window.addEventListener("resize", schedule, { passive: true });
		media.addEventListener("change", schedule);
		schedule();
		dispose = () => {
			cancelAnimationFrame(frame);
			document.removeEventListener("pointermove", move);
			document.documentElement.removeEventListener("pointerleave", leave);
			window.removeEventListener("blur", leave);
			for (const event of events)
				document.removeEventListener(event, schedule, true);
			window.removeEventListener("resize", schedule);
			media.removeEventListener("change", schedule);
			dispose = undefined;
		};
	}
	return () => {
		companions.delete(element);
		element.style.removeProperty("--mascot-look-x");
		element.style.removeProperty("--mascot-look-y");
		delete element.dataset.attention;
		if (!companions.size) dispose?.();
	};
}
