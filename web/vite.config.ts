import { defineConfig } from "vite";

export default defineConfig({
	server: { proxy: { "/api": "http://127.0.0.1:3100" } },
	build: {
		rollupOptions: {
			output: {
				// Hexadecimal content hashes make the immutable URL contract explicit.
				hashCharacters: "hex",
			},
		},
	},
});
