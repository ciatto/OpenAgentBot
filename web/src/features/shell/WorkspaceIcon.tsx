import type { SVGProps } from "react";

// Small, original outline icon set. No icon package or remote assets.
const paths = {
	chat: [
		"M21 11.5a8.5 8.5 0 0 1-8.5 8.5H4l1.5-4.5A8.5 8.5 0 1 1 21 11.5Z",
		"M9 11h7",
		"M9 15h4",
	],
	store: ["M4 9h16l-1 12H5L4 9Z", "M8 10V6a4 4 0 0 1 8 0v4"],
	key: ["M14 14a5 5 0 1 1 3.5-1.5L10 20H6v-4l3-3", "M17 7h.01"],
	flow: [
		"M5 3h5v5H5z",
		"M14 16h5v5h-5z",
		"M14 3h5v5h-5z",
		"M7.5 8v5h9v3",
		"M16.5 8v5",
	],
	channel: [
		"M12 12v.01",
		"M9 9a4 4 0 0 0 0 6",
		"M15 9a4 4 0 0 1 0 6",
		"M6 6a8.5 8.5 0 0 0 0 12",
		"M18 6a8.5 8.5 0 0 1 0 12",
		"M12 13v7",
	],
	users: [
		"M16 21v-2a4 4 0 0 0-4-4H7a4 4 0 0 0-4 4v2",
		"M9.5 11a4 4 0 1 0 0-8 4 4 0 0 0 0 8Z",
		"M17 4a4 4 0 0 1 0 7",
		"M21 21v-2a4 4 0 0 0-3-3.9",
	],
	skill: ["M12 3l3 6 7 1-5 5 1 7-6-3-6 3 1-7-5-5 7-1Z"],
	monitor: ["M3 4h18v13H3z", "M8 21h8", "M12 17v4"],
	building: [
		"M4 21V5l8-3v19",
		"M12 9h8v12",
		"M8 7v1",
		"M8 12v1",
		"M8 17v1",
		"M16 13v1",
		"M16 17v1",
		"M2 21h20",
	],
	settings: [
		"M12 8a4 4 0 1 0 0 8 4 4 0 0 0 0-8Z",
		"M10 2h4l1 3 2 1 3-.5 2 3.5-2 2v2l2 2-2 3.5-3-.5-2 1-1 3h-4l-1-3-2-1-3 .5L2 15l2-2v-2L2 9l2-3.5 3 .5 2-1Z",
	],
	search: ["M10.5 18a7.5 7.5 0 1 1 0-15 7.5 7.5 0 0 1 0 15Z", "m16 16 5 5"],
	sun: [
		"M12 16a4 4 0 1 0 0-8 4 4 0 0 0 0 8Z",
		"M12 2v2M12 20v2M2 12h2m16 0h2M5 5l2 2m10 10 2 2M19 5l-2 2M7 17l-2 2",
	],
	moon: ["M21 13a9 9 0 1 1-10-10 7 7 0 0 0 10 10Z"],
	menu: ["M4 6h16M4 12h16M4 18h16"],
	panel: ["M3 4h18v16H3z", "M15 4v16"],
	plus: ["M12 5v14M5 12h14"],
	chevron: ["m6 9 6 6 6-6"],
	more: ["M5 12h.01M12 12h.01M19 12h.01"],
	pin: ["M9 3h6l-1 6 4 4v2H6v-2l4-4-1-6Z", "M12 15v6"],
	close: ["m6 6 12 12M18 6 6 18"],
	file: ["M5 3h9l5 5v13H5z", "M14 3v6h5", "M9 13h6M9 17h6"],
	git: [
		"M6 7v10",
		"M6 7a2 2 0 1 0 0-4 2 2 0 0 0 0 4Z",
		"M6 21a2 2 0 1 0 0-4 2 2 0 0 0 0 4Z",
		"M18 3v4a6 6 0 0 1-6 6H6",
		"M18 7a2 2 0 1 0 0-4 2 2 0 0 0 0 4Z",
	],
	threads: ["M4 5h16v9H9l-5 4V5Z", "M10 19h10v-5"],
	memory: ["M5 4h14v16H5z", "M9 4v16", "M12 8h4M12 12h4M12 16h3"],
	table: ["M3 4h18v16H3z", "M3 10h18M3 15h18M12 4v16"],
	globe: [
		"M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18Z",
		"M3 12h18M12 3c5 5 5 13 0 18M12 3c-5 5-5 13 0 18",
	],
	attach: ["m9 14 6-6a3 3 0 0 1 4 4l-8 8a5 5 0 0 1-7-7l9-9", "m7 15 8-8"],
	mic: [
		"M9 4a3 3 0 0 1 6 0v8a3 3 0 0 1-6 0Z",
		"M5 10v2a7 7 0 0 0 14 0v-2M12 19v3",
	],
	phone: [
		"M5 3h3l2 5-3 2a13 13 0 0 0 7 7l2-3 5 2v3a2 2 0 0 1-2 2A18 18 0 0 1 3 5a2 2 0 0 1 2-2Z",
	],
	headphones: [
		"M3 13v-1a9 9 0 0 1 18 0v1",
		"M3 13h4v7H4a1 1 0 0 1-1-1zM17 13h4v6a1 1 0 0 1-1 1h-3z",
	],
	cloud: ["M6 18a4 4 0 1 1 1-7.9 5.5 5.5 0 0 1 10.5 1.9A3 3 0 1 1 18 18Z"],
	wallet: ["M3 6h18v14H3z", "M3 9h18M16 14h2"],
	shield: ["M12 3 4 6v6c0 5 8 9 8 9s8-4 8-9V6Z", "m8 12 3 3 5-6"],
	database: [
		"M4 6a8 3 0 1 0 16 0 8 3 0 1 0-16 0",
		"M4 6v12a8 3 0 0 0 16 0V6M4 12a8 3 0 0 0 16 0",
	],
	undo: ["M4 10h10a6 6 0 0 1 0 12", "m9 5-5 5 5 5"],
	redo: ["M20 10H10a6 6 0 0 0 0 12", "m15 5 5 5-5 5"],
	clock: ["M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18Z", "M12 7v5l3 2"],
	calendar: ["M4 6h16v15H4z", "M8 3v6M16 3v6M4 11h16"],
	save: ["M4 3h13l3 3v15H4z", "M8 3v6h8V3M8 21v-8h8v8"],
	play: ["m8 5 12 7-12 7Z"],
	device: ["M7 2h10v20H7z", "M11 18h2"],
	puzzle: [
		"M4 8h5V5a3 3 0 0 1 6 0v3h5v5h-3a3 3 0 0 0 0 6h3v2H4v-5h3a3 3 0 0 0 0-6H4Z",
	],
	refresh: ["M20 10a8 8 0 1 0-2 8", "M20 3v7h-7"],
	arrowUp: ["M12 19V5m-7 7 7-7 7 7"],
	stop: ["M7 7h10v10H7z"],
	bolt: ["m13 2-9 12h7l-1 8 10-12h-7z"],
	sliders: ["M5 3v18M12 3v18M19 3v18", "M2 8h6M9 15h6M16 10h6"],
	copy: ["M8 8h13v13H8z", "M16 4H3v13"],
	reply: ["m9 5-6 6 6 6", "M3 11h11a6 6 0 0 1 6 6v2"],
	trash: ["M4 6h16M9 6V3h6v3M6 6l1 15h10l1-15M10 10v7M14 10v7"],
	check: ["m4 12 5 5 11-11"],
	folder: ["M3 5h7l2 3h9v12H3z"],
} as const;
export type WorkspaceIconName = keyof typeof paths;
export function WorkspaceIcon({
	name,
	size = 18,
	...props
}: SVGProps<SVGSVGElement> & { name: WorkspaceIconName; size?: number }) {
	return (
		<svg
			width={size}
			height={size}
			viewBox="0 0 24 24"
			fill="none"
			stroke="currentColor"
			strokeWidth={1.65}
			strokeLinecap="round"
			strokeLinejoin="round"
			aria-hidden="true"
			focusable="false"
			{...props}
		>
			{paths[name].map((d, i) => (
				<path key={i} d={d} />
			))}
		</svg>
	);
}
