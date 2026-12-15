import assert from "node:assert/strict";
import { test } from "node:test";
import { completedTeamWork, type TeamTask } from "../src/team-activity.ts";

const bots = new Set(["ciatto", "engineer", "designer"]);
const root: TeamTask = {
	id: "root",
	root_id: "chain",
	depth: 0,
	channel_id: "group",
	bot_id: "ciatto",
	status: "succeeded",
};
const child: TeamTask = {
	...root,
	id: "child",
	depth: 1,
	bot_id: "engineer",
	sender_id: "ciatto",
};
const callback: TeamTask = {
	...root,
	id: "callback",
	depth: 2,
	sender_id: "engineer",
};
const before = new Map([
	["root", "succeeded"],
	["child", "succeeded"],
	["callback", "running"],
]);
test("ordinary replies never trigger a party", () =>
	assert.equal(
		completedTeamWork([root], bots, "group", new Map([["root", "running"]])),
		null,
	));
test("a delegated chain waits for the final callback", () =>
	assert.equal(
		completedTeamWork(
			[root, child, { ...callback, status: "running" }],
			bots,
			"group",
			before,
		),
		null,
	));
test("a completed chain includes only its actual participants", () =>
	assert.deepEqual(
		completedTeamWork([root, child, callback], bots, "group", before),
		{ id: "chain", members: ["ciatto", "engineer"] },
	));
test("failed, cancelled and interrupted work cannot celebrate", () => {
	for (const status of ["failed", "cancelled", "interrupted"])
		assert.equal(
			completedTeamWork(
				[root, { ...child, status }, callback],
				bots,
				"group",
				before,
			),
			null,
		);
});
test("another channel and incomplete history cannot celebrate", () => {
	assert.equal(
		completedTeamWork([root, child, callback], bots, "other", before),
		null,
	);
	assert.equal(
		completedTeamWork([child, callback], bots, "group", before),
		null,
	);
});
test("refreshing completed history does not replay a party", () =>
	assert.equal(
		completedTeamWork(
			[root, child, callback],
			bots,
			"group",
			new Map([
				["root", "succeeded"],
				["child", "succeeded"],
				["callback", "succeeded"],
			]),
		),
		null,
	));
