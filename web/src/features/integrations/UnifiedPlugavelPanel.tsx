import { useEffect, useRef, useState } from "react";
import { ApiError } from "../../api-transport";
import { t } from "../i18n/i18n";
import { WorkspaceIcon } from "../shell/WorkspaceIcon";
import {
	revokeUnifiedPlugavel,
	testUnifiedPlugavel,
	startUnifiedPlugavel,
	unifiedPlugavelStatus,
	type UnifiedConnection,
} from "./unified-plugavel";

export function UnifiedPlugavelPanel({ locale }: { locale?: string }) {
	const [connection, setConnection] = useState<UnifiedConnection>();
	const [busy, setBusy] = useState<"loading" | "start" | "disconnect" | "test" | "idle">("loading");
	const [notice, setNotice] = useState<"error" | "revocation_unconfirmed" | "owner_only" | "test_failed" | "test_passed">();
	const last = useRef(0);
	const label = (key: string) => t(locale, "plugavel." + key);

	const reload = async () => {
		const request = ++last.current;
		setBusy("loading");
		setNotice(undefined);
		try {
			const status = await unifiedPlugavelStatus();
			if (last.current === request) setConnection(status);
		} catch (error) {
			if (last.current === request) {
				if (!(error instanceof ApiError && error.status === 403)) setConnection(undefined);
				setNotice(error instanceof ApiError && error.status === 403 ? "owner_only" : "error");
			}
		} finally {
			if (last.current === request) setBusy("idle");
		}
	};
	useEffect(() => {
		void reload();
		return () => { last.current++; };
	}, []);

	const connect = async () => {
		if (busy !== "idle" || !connection || connection.state === "disabled") return;
		const request = ++last.current;
		setBusy("start");
		setNotice(undefined);
		try {
			const url = await startUnifiedPlugavel();
			if (last.current === request) window.location.assign(url);
		} catch (error) {
			if (last.current === request) {
				setNotice(error instanceof ApiError && error.status === 403 ? "owner_only" : "error");
				setBusy("idle");
			}
		}
	};
	const disconnect = async () => {
		if (busy !== "idle" || !connection || connection.state === "disabled") return;
		const request = ++last.current;
		setBusy("disconnect");
		setNotice(undefined);
		try {
			const confirmed = await revokeUnifiedPlugavel();
			if (last.current === request) {
				setConnection({ state: "disconnected" });
				if (!confirmed) setNotice("revocation_unconfirmed");
			}
		} catch {
			if (last.current === request) {
				setConnection(undefined);
				setNotice("error");
			}
		} finally {
			if (last.current === request) setBusy("idle");
		}
	};
	const test = async () => {
		if (busy !== "idle" || connection?.state !== "connected") return;
		const request = ++last.current;
		setBusy("test");
		setNotice(undefined);
		try {
			await testUnifiedPlugavel();
			if (last.current === request) setNotice("test_passed");
		} catch (error) {
			if (last.current === request) {
				setNotice(error instanceof ApiError && error.status === 403 ? "owner_only" : "test_failed");
			}
		} finally {
			if (last.current === request) setBusy("idle");
		}
	};
	const active = connection?.state === "connected";
	const expired = connection?.state === "expired";
	const unverified = connection?.state === "unverified";
	const manageable = connection && connection.state !== "disabled";

	return (
		<section className="v2-card v2-plugavel-panel" aria-label={label("title")}>
			<div className="v2-plugavel-heading">
				<h3 className="v2-section-icon"><WorkspaceIcon name="flow" size={18} /> {label("title")}</h3>
				<button type="button" className="v2-btn" disabled={busy !== "idle"} onClick={() => void reload()}>
					{label("refresh")}
				</button>
			</div>
			<p>{label("intro")}</p>
			{busy === "loading" && <p role="status">{label("loading")}</p>}
			{connection?.state === "disabled" && <p role="status">{label("unavailable")}</p>}
			{active && <p role="status">{label("connected")}</p>}
			{expired && <p role="status">{label("expired")}</p>}
			{notice && <p role={notice === "test_passed" ? "status" : "alert"}>{label(notice)}</p>}
			{active && (
				<div>
					<button type="button" className="v2-btn" disabled={busy !== "idle"} onClick={() => void test()}>
						{label(busy === "test" ? "testing" : "test")}
					</button>
					<p>{label("test_hint")}</p>
				</div>
			)}
			{unverified && <p role="status">{label("unverified")}</p>}
			{manageable && (
				active || unverified ? (
					<button type="button" className="v2-btn" disabled={busy !== "idle"} onClick={() => void disconnect()}>
						{label(busy === "disconnect" ? "disconnecting" : "disconnect")}
					</button>
				) : (
					<button type="button" className="v2-btn v2-btn-primary" disabled={busy !== "idle"} onClick={() => void connect()}>
						{label(busy === "start" ? "starting" : expired ? "reconnect" : "connect")}
					</button>
				)
			)}
			{manageable && !active && !unverified && <p>{label("hint")}</p>}
		</section>
	);
}
