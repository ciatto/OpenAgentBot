import { RenderBoundary } from "./RenderBoundary";
import { recoverBrowserChunk } from "./sdk/chunk-recovery";
import React from "react";
import { createRoot } from "react-dom/client";
import App from "./App";
import "./ciatto-workspace.css";
import "./product.css";
import "./refinements.css";
import "./styles/v2-workspace.css";

// A tab opened before a deploy may still request a removed, hashed lazy chunk.
// Vite emits this event before React's lazy import error reaches the UI.
window.addEventListener("vite:preloadError", (event: Event) => {
	const payload = (event as Event & { payload?: unknown }).payload;
	if (recoverBrowserChunk(payload, true)) event.preventDefault();
});

createRoot(document.getElementById("root")!).render(
	<React.StrictMode>
		<RenderBoundary>
			<App />
		</RenderBoundary>
	</React.StrictMode>,
);
