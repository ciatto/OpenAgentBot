import { expect, it } from "vitest";
import { ToolDirectory } from "./mcp-directory.ts";

it("rechecks schema revisions and never reuses a mutable result or another directory's scope", () => {
  const field = { type: "string", description: "first", examples: ["x".repeat(50000)] };
  const tool = { name: "read", inputSchema: { type: "object", properties: { id: field } } };
  const directory = new ToolDirectory([tool]);
  const describe = () => directory.describe({ name: "read" });
  const one = describe();
  const expected = one.content[0]!.text;
  expect(expected).toContain("first");
  one.content[0]!.text = "changed";
  expect(describe().content[0]!.text).toBe(expected);
  field.description = "second";
  expect(describe().content[0]!.text).toContain("second");
  expect(describe().content[0]!.text).not.toContain("first");
  const revoked = new ToolDirectory([], { withheld: ["read"] });
  expect(revoked.describe({ name: "read" }).isError).toBe(true);
  expect(revoked.call({ name: "read", arguments: {} })).toHaveProperty("answer.isError", true);
  expect(directory.describe({ name: "other" }).content[0]!.text).not.toContain("second");
});
