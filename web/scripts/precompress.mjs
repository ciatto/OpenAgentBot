// Build-time compression only. The Go runtime serves the prebuilt variants;
// no per-request compression or additional production runtime is needed.
import { readdir, readFile, writeFile } from "node:fs/promises";
import { extname, join } from "node:path";
import { brotliCompressSync, constants, gzipSync } from "node:zlib";

const compressible = new Set([
	".html",
	".js",
	".css",
	".json",
	".xml",
	".txt",
	".md",
	".svg",
]);
async function visit(directory) {
	for (const entry of await readdir(directory, { withFileTypes: true })) {
		const path = join(directory, entry.name);
		if (entry.isDirectory()) {
			await visit(path);
		} else if (entry.isFile() && compressible.has(extname(path))) {
			const data = await readFile(path);
			if (data.length < 128) continue;
			const gzip = gzipSync(data, { level: 9 });
			const brotli = brotliCompressSync(data, {
				params: { [constants.BROTLI_PARAM_QUALITY]: 9 },
			});
			if (gzip.length < data.length) await writeFile(path + ".gz", gzip);
			if (brotli.length < data.length) await writeFile(path + ".br", brotli);
		}
	}
}
await visit("dist");
