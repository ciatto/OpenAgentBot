import { expect, it } from "vitest";
import { RECALL_CLOSE, RECALL_OPEN, renderRecall, type RecallPassage } from "./recall.ts";

const snippet = "Sam: " + "Archived delivery schedule and invoice reconciliation. ".repeat(4).trimEnd();
const hit: RecallPassage = { source: "conversation", threadId: "private-id", label: "chat A", snippet };

it("links identical long excerpts within one recall while keeping dates, order and counts", () => {
  const result = renderRecall([{ source: "memory", label: "note", snippet: "Note" }, hit,
    { ...hit, at: Date.UTC(2026, 4, 3, 12) }, hit])!;
  expect(result.conversations).toBe(3);
  expect(result.notes).toBe(1);
  expect(result.text.split(snippet)).toHaveLength(2);
  expect(result.text).toMatch(/\[3\] chat A \(2026-05-\d\d\) — same excerpt as \[2\]/);
  expect(result.text).toContain("[4] chat A (undated) — same excerpt as [2]");
  expect(result.text).not.toContain("private-id");
  expect(renderRecall([hit])!.text).toContain(snippet);
});

it("leaves other sources, authors, near matches and short excerpts alone", () => {
  for (const other of [{ ...hit, threadId: "another" }, { ...hit, label: "chat B" },
    { ...hit, snippet: "Ann" + snippet }, { ...hit, snippet: snippet + "!" },
    { ...hit, source: "memory" as const }, { ...hit, threadId: undefined }]) {
    expect(renderRecall([hit, other])!.text).not.toContain("same excerpt as");
  }
  const short = { ...hit, snippet: "yes" };
  expect(renderRecall([short, short])!.text.split("yes")).toHaveLength(3);
});

it("keeps the original admission budget and both trust boundaries", () => {
  const pair = renderRecall([hit, hit])!;
  const original = renderRecall([hit, { ...hit, threadId: "other" }])!;
  expect(renderRecall([hit, hit, { ...hit, snippet: "extra" }], original.text.length)).toEqual(pair);
  expect(pair.text.startsWith(RECALL_OPEN)).toBe(true);
  expect(pair.text.endsWith(RECALL_CLOSE)).toBe(true);
});
