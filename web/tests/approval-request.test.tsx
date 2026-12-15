import { describe, expect, test } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { ApprovalRequest, hasReviewableRequest } from "../src/ApprovalRequest";

describe("approval review", () => {
	test("requires the immutable fingerprint and an object intent", () => {
		for (const request of [undefined, null, {}, [], "opaque"])
			expect(hasReviewableRequest({ fingerprint: "sha256", request })).toBe(
				false,
			);
		expect(
			hasReviewableRequest({
				request: { arguments: { target: "production" } },
			}),
		).toBe(false);
		expect(
			hasReviewableRequest({
				fingerprint: "sha256",
				request: { arguments: { target: "production" } },
			}),
		).toBe(true);
	});
	test("renders redacted arguments as plain text with target and operation identity", () => {
		const html = renderToStaticMarkup(
			<ApprovalRequest
				approval={{
					fingerprint: "immutable-intent",
					request: {
						tool: "deploy",
						arguments: {
							target: "production",
							token: "[redacted]",
							command: "<script>unsafe()</script>",
						},
					},
				}}
			/>,
		);
		expect(html).toContain("production");
		expect(html).toContain("[redacted]");
		expect(html).toContain("immutable-intent");
		expect(html).toContain("&lt;script&gt;");
		expect(html).not.toContain("<script>");
	});
	test("old approvals remain visible with an explicit review error", () => {
		const html = renderToStaticMarkup(
			<ApprovalRequest approval={{ fingerprint: "existing" }} />,
		);
		expect(html).toContain('role="alert"');
		expect(html).toContain("Atualize antes de aprovar");
	});
	test("uses the server preview to preserve integer IDs beyond JavaScript precision", () => {
		const payload = JSON.parse(
			'{"fingerprint":"f","request":{"arguments":{"id":9007199254740993}},"request_preview":"{\\n  \\"arguments\\": {\\n    \\"id\\": 9007199254740993\\n  }\\n}"}',
		);
		const html = renderToStaticMarkup(<ApprovalRequest approval={payload} />);
		expect(html).toContain("9007199254740993");
		expect(html).not.toContain("9007199254740992");
	});
});
