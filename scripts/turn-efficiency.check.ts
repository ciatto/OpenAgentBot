import { strict as assert } from "node:assert";
import { test } from "node:test";
import { summarize } from "./turn-efficiency.ts";

const row = (changes = {}) => JSON.stringify({
  botId: "private-bot", threadId: "private-thread", turnId: "one", model: "private-model",
  input: 100, cachedInput: 80, output: 20, reasoning: 7, tools: 4, usageStatus: "complete",
  outcome: { status: "ok" }, costUsd: 0.25, costSource: "reported", ...changes,
});

test("adds model shares, counts trace fields once and ignores repeated receipts", async () => {
  const r = await summarize([row(), row(), row({ model: "second", input: 90 }), row({ turnId: "two", tools: 0, costUsd: 0 })]);
  assert.equal(r.completed, 2);
  assert.equal(r.duplicateRows, 1);
  assert.equal(r.metrics.toolCalls.meanKnown, 2);
  assert.equal(r.metrics.reportedUsd.meanKnown, 0.25);
  assert.equal(r.metrics.freshInput.totalKnown, 50);
  assert.equal(r.metrics.cachedInput.totalKnown, 240);
  assert.equal(r.metrics.output.totalKnown, 60);
  assert.equal(r.metrics.reasoning.totalKnown, 14);
  assert.doesNotMatch(JSON.stringify(r), /private|second/);
});

test("unknown, partial and inconsistent counters do not become fresh input", async () => {
  const r = await summarize([row({ cachedInput: undefined, usageStatus: "partial", reasoning: undefined, costUsd: null }),
    row({ turnId: "two", cachedInput: 101, reasoning: 21, costSource: "estimated" }),
    row({ turnId: "three", usageStatus: "unavailable", tools: undefined, costSource: undefined })]);
  assert.equal(r.metrics.input.known, 2);
  assert.equal(r.metrics.freshInput.meanKnown, null);
  assert.equal(r.metrics.cachedInput.unknown, 3);
  assert.equal(r.metrics.reasoning.totalKnown, null);
  assert.equal(r.metrics.toolCalls.unknown, 1);
  assert.equal(r.metrics.estimatedUsd.totalKnown, 0.25);
  assert.equal(r.metrics.reportedUsd.meanKnown, null);
});

test("rejects snapshots, legacy rows, failed turns and conflicting model receipts", async () => {
  const r = await summarize(["{", '{"type":"thread.token-usage.updated","input":999}', row({ turnId: undefined }),
    row({ outcome: { status: "error" } }), row({ turnId: "two" }), row({ turnId: "two", input: 101 })]);
  assert.equal(r.skippedRows, 3);
  assert.equal(r.conflicts, 1);
  assert.equal(r.unsuccessful, 1);
  assert.equal(r.completed, 0);
  assert.equal(r.metrics.toolCalls.meanKnown, null);
});

test("separates conversations and bots and never pools estimates with reported spend", async () => {
  const r = await summarize([row(), row({ model: "other", costSource: "estimated" }),
    row({ threadId: "other", cachedInput: 0, reasoning: 0 }), row({ botId: "another", costUsd: null })]);
  assert.equal(r.completed, 3);
  assert.equal(r.metrics.reportedUsd.known, 1);
  assert.equal(r.metrics.estimatedUsd.known, 0);
  assert.equal(r.metrics.freshInput.totalKnown, 160);
  assert.equal(r.metrics.reasoning.known, 3);
});
