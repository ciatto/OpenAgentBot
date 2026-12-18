import { test } from "node:test";
import assert from "node:assert/strict";
import { museBudget, museContext } from "../server/drivers/muse-budget.ts";
const model = "muse/chat";
const user = content => ({ role: "user", content });
for (const size of [16383, 16384, 16385]) test(String(size), () => {
  const input = "á".repeat(8191) + "x".repeat(size - 16382);
  const check = () => museBudget(model, [user(input)]);
  if (size > 16384) assert.throws(check, /16385/);
  else assert.equal(check().total, size);
});
test("optional data removed by section, required data preserved", () => {
  const big = "x".repeat(38144), policy = "🛡️", assignment = "read only";
  const layout = [["availability", big.length, ""], ["assignment", assignment.length, ""]];
  const context = museContext(model, policy, big + assignment, undefined, layout);
  assert.deepEqual(context, { stable: policy, volatile: assignment });
  const question = "Olá";
  const messages = [{ role: "system", content: policy }, user(assignment + "\n\n" + question)];
  assert.equal(museBudget(model, messages).total, Buffer.byteLength("System:\n" + policy + "\n\nUser:\n" + assignment + "\n\n" + question));
  assert.equal(museContext("other", policy, big + assignment, undefined, layout).volatile, big + assignment);
  assert.equal(museBudget("other", [user(big)]), undefined);
  assert.equal(museContext(model, policy, big, undefined, layout).volatile, big);
});
test("fail before dispatch and redact text", () => {
  let calls = 0;
  assert.throws(() => {
    museBudget(model, [{ role: "system", content: "private".repeat(3000) }, user("Olá")]);
    calls++;
  }, error => !error.message.includes("private") && error.message.includes("21000"));
  assert.equal(calls, 0);
});
test("preserve optional sections through the exact flattened boundary", () => {
  const stable = "rules" + "s".repeat(40), volatile = "r".repeat(50);
  const layouts = [[["soul", 5, ""], ["skills", 40, ""]], [["recent", 50, ""]]];
  for (const total of [112, 16384, 16385]) {
    const preview = [{role: "system", content: stable}, user(volatile + "x".repeat(total - 111))];
    const context = museContext(model, stable, volatile, ...layouts, preview);
    assert.deepEqual(context, total <= 16384 ? {stable, volatile} : {stable: "rules", volatile});
  }
  assert.deepEqual(museContext(model, stable, volatile, ...layouts), {stable, volatile});
});
test("recent opt-outs and receipts count toward the UTF-8 limit", () => {
  const recent = "Opt-out: conta A. Recibo: ação-41. ";
  for (const bytes of [16_383, 16_384, 16_385]) {
    const rest = bytes - Buffer.byteLength(recent);
    const history = recent + "é".repeat(Math.floor(rest / 2)) + "x".repeat(rest % 2);
    const preview = [user(history)];
    const context = museContext(model, "", history, undefined, [["recent", history.length, ""]], preview);
    assert.equal(context.volatile, history);
    const check = () => museBudget(model, [user(context.volatile)]);
    if (bytes > 16_384) assert.throws(check, /UTF-8 byte limit/);
    else {
      const measured = check();
      assert.ok(measured, "muse/chat must return a budget");
      assert.equal(measured.total, bytes);
    }
  }
});
