// node scripts/turn-efficiency.ts [--complete-window] < ledger.jsonl — one authorized tenant.
// The ledger has no expected model count. Only attest after checking the source window.
import { createInterface } from "node:readline";
import type { UsageRow } from "../server/usage-ledger.ts";

const count = (n: unknown): n is number => typeof n === "number" && Number.isSafeInteger(n) && n >= 0;
const metric = () => ({ known: 0, sum: 0 });
function add(bucket: ReturnType<typeof metric>, value: number) {
  bucket.known++;
  bucket.sum += value;
}

type Share = Pick<UsageRow, "input" | "output" | "cachedInput" | "costUsd" | "costSource" | "billing" | "usageStatus">;
type Turn = { status: string; tools?: number; reasoning?: number; shares: Map<string, Share>; conflict: boolean };

export async function summarize(lines: AsyncIterable<string> | Iterable<string>, options: { completeWindow?: boolean } = {}) {
  const turns = new Map<string, Turn>();
  let skippedRows = 0, duplicateRows = 0, conflicts = 0, unsuccessful = 0, completed = 0;
  for await (const line of lines) {
    let row: UsageRow;
    try { row = JSON.parse(line); } catch { skippedRows++; continue; }
    const status = row?.outcome?.status;
    if (!row || ![row.botId, row.threadId, row.turnId, row.model].every(x => typeof x === "string" && x.trim().length > 0) ||
        !status || !["ok", "error", "interrupted", "ended"].includes(status)) {
      skippedRows++;
      continue;
    }
    const key = JSON.stringify([row.botId, row.threadId, row.turnId]);
    const { tools, reasoning, input, output, cachedInput, costUsd, costSource, billing, usageStatus } = row;
    let turn = turns.get(key);
    if (!turn) {
      turn = { status, tools, reasoning, shares: new Map(), conflict: false };
      turns.set(key, turn);
    }
    // completedTurnRows splits spend by model but copies the same trace onto every share.
    if (turn.status !== status || turn.tools !== tools || turn.reasoning !== reasoning) turn.conflict = true;
    const share = { input, output, cachedInput, costUsd, costSource, billing, usageStatus };
    const previous = turn.shares.get(row.model);
    if (!previous) turn.shares.set(row.model, share);
    else if (JSON.stringify(previous) === JSON.stringify(share)) duplicateRows++;
    else turn.conflict = true;
  }

  const windowCoverage = skippedRows ? "invalid" : options.completeWindow === true ? "attested" : "unverified";
  const billing = { subscription: 0, local: 0, metered: 0, mixedOrUnknown: 0 };
  let incompleteUsageTurns = 0;
  const metrics = {
    input: metric(), freshInput: metric(), cachedInput: metric(), output: metric(), reasoning: metric(),
    toolCalls: metric(), meteredReportedUsd: metric(), meteredEstimatedUsd: metric(),
  };
  for (const turn of turns.values()) {
    if (turn.conflict) { conflicts++; continue; }
    if (turn.status !== "ok") { unsuccessful++; continue; }
    completed++;
    if (count(turn.tools)) add(metrics.toolCalls, turn.tools);
    const shares = [...turn.shares.values()];
    const complete = shares.every(s => s.usageStatus === "complete");
    if (!complete) incompleteUsageTurns++;
    if (windowCoverage !== "attested") {
      billing.mixedOrUnknown++;
      continue;
    }
    if (complete) {
      if (shares.every(s => count(s.input))) {
        const input = shares.reduce((sum, s) => sum + s.input, 0);
        add(metrics.input, input);
        if (shares.every(s => count(s.cachedInput) && s.cachedInput <= s.input)) {
          const cache = shares.reduce((sum, s) => sum + s.cachedInput!, 0);
          add(metrics.cachedInput, cache);
          add(metrics.freshInput, input - cache);
        }
      }
      if (shares.every(s => count(s.output))) {
        const output = shares.reduce((sum, s) => sum + s.output, 0);
        add(metrics.output, output);
        if (count(turn.reasoning) && turn.reasoning <= output) add(metrics.reasoning, turn.reasoning);
      }
    }
    const mode = shares[0]?.billing;
    if ((mode !== "subscription" && mode !== "local" && mode !== "metered") || !shares.every(s => s.billing === mode)) {
      billing.mixedOrUnknown++;
      continue;
    }
    billing[mode]++;
    if (mode !== "metered") continue;
    for (const source of ["reported", "estimated"] as const) {
      if (source === "estimated" && (!complete || !shares.every(s =>
        count(s.input) && count(s.output) && count(s.cachedInput) && s.cachedInput <= s.input))) continue;
      if (shares.every(s => s.costSource === source && typeof s.costUsd === "number" && Number.isFinite(s.costUsd) && s.costUsd >= 0)) {
        add(source === "reported" ? metrics.meteredReportedUsd : metrics.meteredEstimatedUsd, shares.reduce((sum, s) => sum + s.costUsd!, 0));
      }
    }
  }
  const describe = ({ known, sum }: ReturnType<typeof metric>) => ({
    known, unknown: completed - known, totalKnown: known ? sum : null, meanKnown: known ? sum / known : null,
  });
  const summary = {
    input: describe(metrics.input), freshInput: describe(metrics.freshInput), cachedInput: describe(metrics.cachedInput),
    output: describe(metrics.output), reasoning: describe(metrics.reasoning), toolCalls: describe(metrics.toolCalls),
    meteredReportedUsd: describe(metrics.meteredReportedUsd), meteredEstimatedUsd: describe(metrics.meteredEstimatedUsd),
  };
  return {
    unit: "turn", completed, unsuccessful, conflicts, duplicateRows, skippedRows, incompleteUsageTurns,
    windowCoverage, missingModelSharesDetectable: false, billing, metrics: summary,
  };
}

if (import.meta.main) {
  const lines = createInterface({ input: process.stdin, crlfDelay: Infinity });
  console.log(JSON.stringify(await summarize(lines, { completeWindow: process.argv.includes("--complete-window") })));
}
