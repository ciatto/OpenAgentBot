import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { refineFocus } from "./review-signals.ts";
import { createSkillReview, type ReviewChange, type ReviewMessage, type SkillReviewDeps } from "./skill-review.ts";

const BOT = { id: "bot-1", name: "Scout" };
const say = (role: "user" | "bot", text: string, turnId?: string): ReviewMessage => ({ role, kind: "text", text, ...(turnId ? { turnId } : {}) });
const skillMd = (name: string) => `---\nname: ${name}\ndescription: Does ${name}.\n---\n\n# ${name}\n\n## Procedure\n1. Do it.\n`;
const CREATE = JSON.stringify({ changes: [{ action: "create", skill_md: skillMd("chart-making"), gist: "Charts." }] });

describe("a /refine message", () => {
  it("is a review request with its focus, and nothing else is", () => {
    expect(refineFocus("/refine")).toBe("");
    expect(refineFocus("/refine Check whether the saved weekly sales brief already puts net sales above gross sales.")).toBe("Check whether the saved weekly sales brief already puts net sales above gross sales.");
    for (const text of ["review this conversation", "/refinery opening hours", "/refine-x the totals", "please /refine this", "Refine the copy on this tagline"]) expect(refineFocus(text), text).toBeNull();
  });
});

describe("Review this now", () => {
  let dir: string;
  beforeEach(() => { dir = mkdtempSync(join(tmpdir(), "omb-review-now-")); });
  afterEach(() => rmSync(dir, { recursive: true, force: true }));

  function harness(overrides: Partial<SkillReviewDeps> = {}) {
    const state = { enabled: true, busy: false, prompts: [] as string[], applied: [] as ReviewChange[], answer: CREATE, hold: null as Promise<void> | null };
    const review = createSkillReview({
      enabled: () => state.enabled,
      threshold: () => 10,
      signalsOnly: () => true,
      bot: (id) => (id === BOT.id ? BOT : undefined),
      engine: () => ({ generateText: async (prompt) => { state.prompts.push(prompt); if (state.hold) await state.hold; return state.answer; } }),
      busy: () => state.busy,
      transcript: () => ({ messages: [say("user", "make me a chart"), say("bot", "Here it is", "t1")], room: false }),
      skills: () => [],
      currentSha: () => null,
      apply: (_botId, _threadId, change) => { state.applied.push(change); return { ok: true }; },
      statePath: join(dir, "skill-review.json"),
      settleDelayMs: 0,
      ...overrides,
    });
    return { review, state };
  }

  it("reviews at once, below the step count and with signals only on, and gives the review the focus", async () => {
    const { review, state } = harness();
    const report = await review.reviewNow(BOT.id, "thread-a", "the chart colours");
    expect(report).toMatchObject({ state: "applied", applied: ["chart-making"] });
    expect(state.prompts).toHaveLength(1);
    expect(state.prompts[0]).toContain("The person explicitly requested this review with the following focus");
    expect(state.prompts[0]).toContain("<focus>\nthe chart colours\n</focus>");
    expect(JSON.parse(readFileSync(join(dir, "skill-review.json"), "utf8")).counters[0]).not.toHaveProperty("focus");
  });

  it("goes through the same write path, so a refused change stays refused", async () => {
    const { review } = harness({ apply: () => ({ ok: false, error: "this conversation cannot apply skill changes without review" }) });
    expect(await review.reviewNow(BOT.id, "thread-a")).toMatchObject({ state: "nothing", applied: [], refused: [{ name: "chart-making" }] });
  });

  it("asked while a review is running for the bot, records this request and runs it once that review ends", async () => {
    const { review, state } = harness();
    let release: () => void = () => {};
    state.hold = new Promise((done) => { release = done; });
    const first = review.reviewNow(BOT.id, "thread-a");
    expect(await review.reviewNow(BOT.id, "thread-a", "anything")).toEqual({ state: "queued", applied: [] });
    expect(state.prompts).toHaveLength(1);
    state.hold = null;
    release();
    await first;
    await new Promise((done) => setImmediate(done));
    await review.idle();
    expect(state.prompts).toHaveLength(2);
    expect(state.prompts[1]).toContain("<focus>\nanything\n</focus>");
  });

  it("waits while the bot is working, then runs once it settles", async () => {
    const { review, state } = harness();
    state.busy = true;
    expect(await review.reviewNow(BOT.id, "thread-a", "dates")).toEqual({ state: "queued", applied: [] });
    expect(state.prompts).toHaveLength(0);
    state.busy = false;
    review.botSettled(BOT.id);
    await new Promise((done) => setImmediate(done));
    await new Promise((done) => setTimeout(done, 0));
    await review.idle();
    expect(state.prompts).toHaveLength(1);
    expect(state.prompts[0]).toContain("<focus>\ndates\n</focus>");
  });

  it("is refused while skill review is off", async () => {
    const { review, state } = harness();
    state.enabled = false;
    expect(await review.reviewNow(BOT.id, "thread-a")).toEqual({ state: "skipped", applied: [], note: "switched off" });
    expect(state.prompts).toHaveLength(0);
  });

  it("asked in the chat, starts once the turn settles even below the step count", async () => {
    const { review, state } = harness();
    review.noteTurn(BOT.id, "thread-a", 1, "asked", "keep the legend");
    review.botSettled(BOT.id);
    await new Promise((done) => setTimeout(done, 0));
    await review.idle();
    expect(state.prompts).toHaveLength(1);
    expect(state.prompts[0]).toContain("<focus>\nkeep the legend\n</focus>");
  });

  const settle = async (review: { idle(): Promise<void> }) => {
    for (let round = 0; round < 4; round += 1) {
      await new Promise((done) => setTimeout(done, 0));
      await review.idle();
    }
  };

  it("tells a queued request its final result once the review that covers it ends", async () => {
    const { review, state } = harness();
    let release: () => void = () => {};
    state.hold = new Promise((done) => { release = done; });
    const heard: string[] = [];
    const first = review.reviewNow(BOT.id, "thread-a");
    expect(await review.reviewNow(BOT.id, "thread-a", "dates", (report) => heard.push(report.state))).toEqual({ state: "queued", applied: [] });
    state.answer = JSON.stringify({ changes: [] });
    state.hold = null;
    release();
    await first;
    expect(heard).toEqual([]);
    await settle(review);
    expect(state.prompts).toHaveLength(2);
    expect(heard).toEqual(["nothing"]);
  });

  it("keeps a request made during a review when that review applies its change", async () => {
    let review: ReturnType<typeof createSkillReview> | undefined;
    const made = harness({ apply: (botId, threadId) => { review!.noteSkillChange(botId, threadId); return { ok: true }; } });
    review = made.review;
    let release: () => void = () => {};
    made.state.hold = new Promise((done) => { release = done; });
    review.noteTurn(BOT.id, "thread-a", 3, null);
    const first = review.reviewNow(BOT.id, "thread-a");
    expect(await review.reviewNow(BOT.id, "thread-a", "the legend")).toMatchObject({ state: "queued" });
    made.state.hold = null;
    release();
    expect(await first).toMatchObject({ state: "applied" });
    await settle(review);
    expect(made.state.prompts).toHaveLength(2);
    expect(made.state.prompts[1]).toContain("<focus>\nthe legend\n</focus>");
  });

  it("clears an answered request even when a tool recovered during its review", async () => {
    const { review, state } = harness();
    let release: () => void = () => {};
    state.hold = new Promise((done) => { release = done; });
    state.answer = JSON.stringify({ changes: [] });
    const first = review.reviewNow(BOT.id, "thread-a");
    review.noteTurn(BOT.id, "thread-a", 3, "tool-recovery");
    state.hold = null;
    release();
    expect(await first).toMatchObject({ state: "nothing" });
    await settle(review);
    expect(state.prompts).toHaveLength(1);
    expect(review.status(BOT.id, "thread-a").steps).toBe(3);
  });

  it("runs a queued request even when the routine's daily review is spent", async () => {
    const { review, state } = harness({ claim: () => false });
    let release: () => void = () => {};
    state.hold = new Promise((done) => { release = done; });
    const first = review.reviewNow(BOT.id, "thread-a");
    await review.reviewNow(BOT.id, "thread-b");
    state.hold = null;
    release();
    await first;
    await settle(review);
    expect(state.prompts).toHaveLength(2);
  });

  it("does not hold a newer request back for the retry delay when an older review fails", async () => {
    let calls = 0;
    const made = harness({ engine: () => ({ generateText: async (prompt) => {
      calls += 1;
      made.state.prompts.push(prompt);
      if (calls === 1) { await made.state.hold; throw new Error("engine down"); }
      return made.state.answer;
    } }) });
    const { review, state } = made;
    let release: () => void = () => {};
    state.hold = new Promise((done) => { release = done; });
    const first = review.reviewNow(BOT.id, "thread-a");
    await review.reviewNow(BOT.id, "thread-a", "again");
    release();
    expect(await first).toMatchObject({ state: "failed" });
    await settle(review);
    expect(state.prompts).toHaveLength(2);
    expect(state.prompts[1]).toContain("<focus>\nagain\n</focus>");
  });
  it("keeps simultaneous busy requests FIFO with private, independent results", async () => {
    const { review, state } = harness();
    state.busy = true;
    const heard: string[] = [];
    const reports = await Promise.all(["private-first", "private-second", ""].map((focus) =>
      review.reviewNow(BOT.id, "thread-a", focus, (report) => {
        heard.push(focus + "/" + report.state);
        state.answer = JSON.stringify({ changes: [] });
      })));
    expect(reports.map((r) => r.state)).toEqual(["queued", "queued", "queued"]);
    expect(readFileSync(join(dir, "skill-review.json"), "utf8")).not.toContain("private-");
    state.busy = false;
    review.botSettled(BOT.id);
    await settle(review);
    expect(state.prompts.map((p) => p.match(/<focus>\n(.*?)\n<\/focus>/)?.[1])).toEqual(["private-first", "private-second", undefined]);
    expect(heard).toEqual(["private-first/applied", "private-second/nothing", "/nothing"]);
  });

  it("isolates queued failures and discards dropped requests before thread reuse", async () => {
    const prompts: string[] = [], heard: string[] = [];
    const { review, state } = harness({ engine: () => ({ generateText: async (prompt) => {
      prompts.push(prompt);
      if (prompts.length === 1) throw new Error("offline");
      return CREATE;
    } }) });
    state.busy = true;
    const ask = (focus: string) => review.reviewNow(BOT.id, "thread-a", focus, (r) => heard.push(focus + "/" + r.state));
    await ask("discarded");
    review.dropThread("thread-a");
    await Promise.all([ask("alpha"), ask("beta")]);
    state.busy = false;
    review.botSettled(BOT.id);
    await settle(review);
    expect(prompts).toHaveLength(2);
    expect(prompts[0]).toContain("<focus>\nalpha\n");
    expect(prompts[1]).toContain("<focus>\nbeta\n");
    expect(heard).toEqual(["alpha/failed", "beta/applied"]);
  });

  it("retries a lone failure with its focus and reports only once", async () => {
    const prompts: string[] = [], heard: string[] = [];
    const { review, state } = harness({ engine: () => ({ generateText: async (prompt) => {
      prompts.push(prompt);
      if (prompts.length === 1) throw new Error("offline");
      return CREATE;
    } }) });
    state.busy = true;
    await review.reviewNow(BOT.id, "thread-a", "retry-focus", (r) => heard.push(r.state));
    state.busy = false;
    review.botSettled(BOT.id);
    await settle(review);
    expect(prompts).toHaveLength(1);
    await review.run(BOT.id, "thread-a");
    expect(prompts).toHaveLength(2);
    for (const prompt of prompts) expect(prompt).toContain("<focus>\nretry-focus\n");
    expect(heard).toEqual(["failed"]);
  });

  it("preserves both chat requests across deferred application and isolates other threads", async () => {
    const { review, state } = harness();
    const heard: string[] = [];
    let release = () => {};
    state.hold = new Promise<void>((resolve) => { release = resolve; });
    const first = review.reviewNow(BOT.id, "thread-a", "initial", (r) => heard.push(r.state));
    state.busy = true;
    review.noteTurn(BOT.id, "thread-a", 0, "asked", "one");
    review.noteTurn(BOT.id, "thread-a", 0, "asked", "two");
    await review.reviewNow(BOT.id, "thread-b", "other");
    expect(readFileSync(join(dir, "skill-review.json"), "utf8")).not.toContain('"focus"');
    release();
    expect((await first).state).toBe("deferred");
    expect(heard).toEqual([]);
    state.busy = false;
    review.botSettled(BOT.id);
    await settle(review);
    const focuses = state.prompts.map((p) => p.match(/<focus>\n(.*?)\n<\/focus>/)?.[1]);
    expect(focuses.filter((f) => f !== "other")).toEqual(["initial", "one", "two"]);
    expect(focuses.filter((f) => f === "other")).toHaveLength(1);
    expect(heard).toEqual(["applied"]);
  });

  it("queues behind an earlier request even after busy clears before settlement", async () => {
    const { review, state } = harness();
    const heard: string[] = [];
    state.busy = true;
    await review.reviewNow(BOT.id, "thread-a", "first", (r) => {
      heard.push("first/" + r.state);
      state.answer = JSON.stringify({ changes: [] });
    });
    state.busy = false;
    const second = await review.reviewNow(BOT.id, "thread-a", "second", (r) => heard.push("second/" + r.state));
    await settle(review);
    expect(second.state).toBe("queued");
    expect(heard).toEqual(["first/applied", "second/nothing"]);
    expect(state.prompts[0]).toContain("<focus>\nfirst\n");
    expect(state.prompts[1]).toContain("<focus>\nsecond\n");
  });

  it("does not displace a retry in flight when a new request arrives", async () => {
    const prompts: string[] = [], heard: string[] = [];
    let release = () => {};
    const hold = new Promise<void>((resolve) => { release = resolve; });
    const { review } = harness({ engine: () => ({ generateText: async (prompt) => {
      prompts.push(prompt);
      if (prompts.length === 1) throw new Error("offline");
      if (prompts.length === 2) await hold;
      return CREATE;
    } }) });
    expect((await review.reviewNow(BOT.id, "thread-a", "first")).state).toBe("failed");
    const retry = review.run(BOT.id, "thread-a");
    const second = await review.reviewNow(BOT.id, "thread-a", "second", (r) => heard.push(r.state));
    release();
    await retry;
    await settle(review);
    expect(second.state).toBe("queued");
    expect(prompts.map((p) => p.match(/<focus>\n(.*?)\n<\/focus>/)?.[1])).toEqual(["first", "first", "second"]);
    expect(heard).toEqual(["applied"]);
  });
});
