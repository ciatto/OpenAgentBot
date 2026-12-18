import { strict as assert } from "node:assert";
import { test } from "node:test";
import { summarize } from "./turn-efficiency.ts";

const attested = (rows: string[]) => summarize(rows, { completeWindow: true });
const row = (changes = {}) => JSON.stringify({
  botId: "private-bot", threadId: "private-thread", turnId: "one", model: "private-model",
  input: 100, cachedInput: 80, output: 20, reasoning: 7, tools: 4, usageStatus: "complete",
  outcome: { status: "ok" }, costUsd: 0.25, costSource: "reported", billing: "metered", ...changes,
});

test("adds model shares, counts trace fields once and ignores repeated receipts", async () => {
  const r = await attested([row(), row(), row({ model: "second", input: 90 }), row({ turnId: "two", tools: 0, costUsd: 0 })]);
  assert.equal(r.completed, 2);
  assert.equal(r.duplicateRows, 1);
  assert.equal(r.metrics.toolCalls.meanKnown, 2);
  assert.equal(r.metrics.meteredReportedUsd.meanKnown, 0.25);
  assert.equal(r.metrics.freshInput.totalKnown, 50);
  assert.equal(r.metrics.cachedInput.totalKnown, 240);
  assert.equal(r.metrics.output.totalKnown, 60);
  assert.equal(r.metrics.reasoning.totalKnown, 14);
  assert.doesNotMatch(JSON.stringify(r), /private|second/);
});

test("unknown, partial and inconsistent counters do not become fresh input", async () => {
  const r = await attested([row({ cachedInput: undefined, usageStatus: "partial", reasoning: undefined, costUsd: null }),
    row({ turnId: "two", cachedInput: 101, reasoning: 21, costSource: "estimated" }),
    row({ turnId: "three", usageStatus: "unavailable", tools: undefined, costSource: undefined })]);
  assert.equal(r.metrics.input.known, 1);
  assert.equal(r.metrics.freshInput.meanKnown, null);
  assert.equal(r.metrics.cachedInput.unknown, 3);
  assert.equal(r.metrics.reasoning.totalKnown, null);
  assert.equal(r.metrics.toolCalls.unknown, 1);
  assert.equal(r.metrics.meteredEstimatedUsd.totalKnown, null);
  assert.equal(r.metrics.meteredReportedUsd.meanKnown, null);
});

test("rejects snapshots, legacy rows, failed turns and conflicting model receipts", async () => {
  const r = await attested(["{", '{"type":"thread.token-usage.updated","input":999}', row({ turnId: undefined }),
    row({ outcome: { status: "error" } }), row({ turnId: "two" }), row({ turnId: "two", input: 101 })]);
  assert.equal(r.skippedRows, 3);
  assert.equal(r.conflicts, 1);
  assert.equal(r.unsuccessful, 1);
  assert.equal(r.completed, 0);
  assert.equal(r.metrics.toolCalls.meanKnown, null);
});

test("separates conversations and bots and never pools estimates with reported spend", async () => {
  const r = await attested([row(), row({ model: "other", costSource: "estimated" }),
    row({ threadId: "other", cachedInput: 0, reasoning: 0 }), row({ botId: "another", costUsd: null })]);
  assert.equal(r.completed, 3);
  assert.equal(r.metrics.meteredReportedUsd.known, 1);
  assert.equal(r.metrics.meteredEstimatedUsd.known, 0);
  assert.equal(r.metrics.freshInput.totalKnown, 160);
  assert.equal(r.metrics.reasoning.known, 3);
});

test("partial fallback zeros and partial model shares cannot prove usage", async () => {
  const r = await attested([
    row({ input: 0, output: 0, usageStatus: "partial", cachedInput: undefined, costSource: "estimated" }),
    row({ turnId: "two" }), row({ turnId: "two", model: "other", usageStatus: "partial" }),
  ]);
  assert.equal(r.incompleteUsageTurns, 2);
  for (const metric of [r.metrics.input, r.metrics.output, r.metrics.cachedInput, r.metrics.freshInput, r.metrics.reasoning]) {
    assert.equal(metric.known, 0);
    assert.equal(metric.totalKnown, null);
  }
  assert.equal(r.metrics.toolCalls.totalKnown, 8);
  assert.equal(r.metrics.meteredEstimatedUsd.known, 0);
  assert.equal(r.metrics.meteredReportedUsd.totalKnown, 0.5);
});

test("explicit complete zero remains distinct from missing data", async () => {
  const r = await attested([row({ input: 0, output: 0, cachedInput: 0, reasoning: 0, tools: 0, costUsd: 0 })]);
  for (const metric of [r.metrics.input, r.metrics.output, r.metrics.freshInput, r.metrics.cachedInput,
    r.metrics.reasoning, r.metrics.toolCalls, r.metrics.meteredReportedUsd]) {
    assert.equal(metric.known, 1);
    assert.equal(metric.totalKnown, 0);
  }
});

test("a missing model is undetectable without window evidence and invalid rows void attestation", async () => {
  const partial = await summarize([row()]);
  assert.equal(partial.windowCoverage, "unverified");
  assert.equal(partial.missingModelSharesDetectable, false);
  assert.equal(partial.metrics.input.meanKnown, null);
  assert.equal(partial.metrics.meteredReportedUsd.totalKnown, null);
  assert.equal(partial.metrics.toolCalls.totalKnown, 4);
  const broken = await attested([row(), row({ model: undefined })]);
  assert.equal(broken.windowCoverage, "invalid");
  assert.equal(broken.metrics.output.unknown, 1);
});

test("billing mode and source must be homogeneous, explicit and metered for USD metrics", async () => {
  const r = await attested([
    row({ billing: "subscription", costSource: "estimated" }), row({ turnId: "two", billing: "local" }),
    row({ turnId: "three", billing: undefined }), row({ turnId: "four", costSource: "estimated" }),
    row({ turnId: "five" }), row({ turnId: "five", model: "b", billing: "subscription" }),
    row({ turnId: "six" }), row({ turnId: "six", model: "b", costSource: "estimated" }),
  ]);
  assert.deepEqual(r.billing, { subscription: 1, local: 1, metered: 2, mixedOrUnknown: 2 });
  assert.equal(r.metrics.meteredReportedUsd.known, 0);
  assert.equal(r.metrics.meteredEstimatedUsd.known, 1);
  assert.equal(r.metrics.meteredEstimatedUsd.totalKnown, 0.25);
});

test("blank identifiers invalidate an attested window without merging unrelated turns", async () => {
  for (const field of ["botId", "threadId", "turnId", "model"]) {
    const report = await attested([row(), row({ [field]: " \t " })]);
    assert.equal(report.skippedRows, 1, field);
    assert.equal(report.completed, 1);
    assert.equal(report.windowCoverage, "invalid");
    assert.equal(report.metrics.input.totalKnown, null);
  }
});
