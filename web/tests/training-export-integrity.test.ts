import { expect, test } from "bun:test";
import { verifyTrainingDatasetExport } from "../src/api";

test("reviewed training export checks exact bytes, digest header and size", async () => {
	const blob = new Blob(['{"approved":true}\n']);
	const digest = Array.from(
		new Uint8Array(
			await crypto.subtle.digest("SHA-256", await blob.arrayBuffer()),
		),
		(x) => x.toString(16).padStart(2, "0"),
	).join("");
	await expect(
		verifyTrainingDatasetExport(blob, digest, digest),
	).resolves.toBeUndefined();
	await expect(
		verifyTrainingDatasetExport(new Blob(["tampered"]), digest, digest),
	).rejects.toThrow("divergente");
	await expect(verifyTrainingDatasetExport(blob, digest, null)).rejects.toThrow(
		"Integridade",
	);
	await expect(verifyTrainingDatasetExport(blob, "bad", "bad")).rejects.toThrow(
		"Integridade",
	);
	await expect(
		verifyTrainingDatasetExport(
			new Blob(["x".repeat(96 * 1024 + 1)]),
			digest,
			digest,
		),
	).rejects.toThrow("Integridade");
});
