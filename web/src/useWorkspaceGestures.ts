import { useEffect } from "react";

// App gestures stay inside the workspace. Single-finger scrolling remains native.
export function useWorkspaceGestures() {
	useEffect(() => {
		const withinApp = (event: Event) =>
			event.target instanceof Element &&
			!!event.target.closest(".cw-shell,.cw-login");
		const gesture = (event: Event) => {
			if (withinApp(event) && event.cancelable) event.preventDefault();
		};
		const touch = (event: TouchEvent) => {
			if (event.touches.length > 1) gesture(event);
		};
		document.addEventListener("gesturestart", gesture, { passive: false });
		document.addEventListener("gesturechange", gesture, { passive: false });
		document.addEventListener("touchmove", touch, { passive: false });
		return () => {
			document.removeEventListener("gesturestart", gesture);
			document.removeEventListener("gesturechange", gesture);
			document.removeEventListener("touchmove", touch);
		};
	}, []);
}
