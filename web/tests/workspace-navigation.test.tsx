import { expect, test } from "bun:test";
import { WORKSPACE_NAV } from "../src/features/shell/AppRail";
import { orderWorkspaceGroups } from "../src/features/shell/Sidebar";
import type { Group } from "../src/types";

test("sector hierarchy renders children once and keeps filtered children reachable", () => {
	const make = (id: string, kind: string, parent_id?: string) =>
		({
			id,
			name: id,
			kind,
			parent_id,
			members: [],
			context: "",
			revision: 1,
		}) as Group;
	const sector = make("sector", "sector"),
		child = make("child", "team", "sector"),
		orphan = make("orphan", "team", "missing");
	expect(
		orderWorkspaceGroups([child, sector, orphan]).map(({ group, depth }) => [
			group.id,
			depth,
		]),
	).toEqual([
		["sector", 0],
		["child", 1],
		["orphan", 0],
	]);
	expect(
		orderWorkspaceGroups([child]).map(({ group, depth }) => [group.id, depth]),
	).toEqual([["child", 0]]);
});
test("workspace navigation retains all routes with four primary entries on desktop and mobile", () => {
	expect(WORKSPACE_NAV.map((item) => item.id).sort()).toEqual([
		"channels",
		"chat",
		"crm",
		"enterprise",
		"marketplace",
		"providers",
		"runners",
		"settings",
		"skills",
		"workflows",
	]);
	expect(
		WORKSPACE_NAV.filter((item) => item.primary).map((item) => item.id),
	).toEqual(["chat", "workflows", "marketplace", "settings"]);
});

test("all six secondary tools remain available through More", () => {
	expect(
		WORKSPACE_NAV.filter((item) => !item.primary).map((item) => item.id),
	).toEqual([
		"providers",
		"channels",
		"crm",
		"skills",
		"runners",
		"enterprise",
	]);
});
