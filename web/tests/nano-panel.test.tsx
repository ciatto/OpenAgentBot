import { expect, test } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { downloadNanoModel } from "../src/api";
import { NanoTrainingPanel } from "../src/features/enterprise/NanoTrainingPanel";

test("Nano enrollment requires an online, opted-in runner with a valid digest", () => {
	const panel = (status: string, enabled: boolean, digest: string) =>
		renderToStaticMarkup(
			<NanoTrainingPanel
				runners={[
					{
						id: "r",
						created_at: "",
						hostname: "",
						name: "private",
						os: "",
						arch: "",
						status,
						capabilities: {
							nano_available: enabled,
							nano_dataset_sha256: digest,
						},
					},
				]}
			/>,
		);
	const digest = "a".repeat(64);
	expect(panel("offline", true, digest)).toBe("");
	expect(panel("online", false, digest)).toBe("");
	expect(panel("online", true, "wrong")).toBe("");
	expect(panel("online", true, digest)).toContain("Iniciar treino Nano");
});

test("Nano downloads require a verified digest for the full INT4 size range", async () => {
	const original = globalThis.fetch;
	const bytes = new Uint8Array(260000);
	const sha = new Bun.CryptoHasher("sha256").update(bytes).digest("hex");
	try {
		globalThis.fetch = Object.assign(
			async (url: string, options: RequestInit) => {
				expect(url).toBe("/api/nano-jobs/model_1/model");
				expect(options.credentials).toBe("same-origin");
				expect(options.cache).toBe("no-store");
				return new Response(bytes, { headers: { "X-SHA256": sha } });
			},
			original,
		);
		expect((await downloadNanoModel("model_1", sha)).size).toBe(bytes.length);
		bytes[3] = 1;
		await expect(downloadNanoModel("model_1", sha)).rejects.toThrow("SHA-256");
	} finally {
		globalThis.fetch = original;
	}
});
