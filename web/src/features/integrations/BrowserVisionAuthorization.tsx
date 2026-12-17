import { useEffect, useState } from "react";
import { apiDelete, apiGet, apiPost } from "../../api-transport";
import { isVisionLocalOrigin, visionAuthorizationURL } from "../../sdk/plugavel/vision";

type Status = { configured: boolean; ready: boolean };

export function BrowserVisionAuthorization() {
	const origin = typeof window === "undefined" ? "" : window.location.origin;
	const local = isVisionLocalOrigin(origin);
	const [status, setStatus] = useState<Status | null>(null);
	const [busy, setBusy] = useState(false);
	const [link, setLink] = useState("");
	const [error, setError] = useState("");
	const refresh = async () => {
		setBusy(true);
		setError("");
		setStatus(null);
		try { setStatus(await apiGet<Status>("/api/browser-vision/oauth/status")); }
		catch { setError("Não foi possível confirmar a autorização local."); }
		finally { setBusy(false); }
	};
	useEffect(() => {
		if (!local) return;
		let active = true;
		void apiGet<Status>("/api/browser-vision/oauth/status").then(s => {
			if (active) setStatus(s);
		}, () => { if (active) setError("Não foi possível confirmar a autorização local."); });
		return () => { active = false; };
	}, [local]);
	if (!local) return null;

	const begin = async () => {
		setBusy(true); setLink(""); setError(""); setStatus(null);
		try {
			const res = await apiPost<{ authorize_url: string }>("/api/browser-vision/oauth/start", {});
			setLink(visionAuthorizationURL(res.authorize_url, origin));
		} catch { setError("Autorização indisponível. Verifique a conta Core e o cliente público local; cancele uma solicitação anterior, se necessário."); }
		finally { setBusy(false); }
	};
	const revoke = async () => {
		setBusy(true); setError(""); setLink(""); setStatus(null);
		try {
			await apiDelete("/api/browser-vision/oauth");
			setStatus({ configured: true, ready: false });
		} catch { setError("Não foi possível cancelar a autorização."); }
		finally { setBusy(false); }
	};

	return <section className="v2-plugavel-connection" aria-label="Plugável Browser Use">
		<strong>Plugável Browser Use</strong>
		<p>Autorize o Router para uma análise visual. A autorização não inicia a captura da tela. Cada análise exige confirmação separada no dispositivo.</p>
		<p role="status">{status === null ? "Autorização ainda não confirmada." : !status.configured ? "Cliente OAuth local não configurado." : status.ready ? "Autorização encontrada na última consulta. Ela expira em até 60 segundos e é de uso único." : "Nenhuma autorização disponível."}</p>
		{status?.configured && !status.ready && !link && <button type="button" className="v2-btn v2-btn-primary" disabled={busy} onClick={() => void begin()}>Autorizar Router</button>}
		{link && <a className="v2-btn v2-btn-primary" href={link} target="_blank" rel="noopener noreferrer">Abrir autorização Core</a>}
		<button type="button" className="v2-btn" disabled={busy} onClick={() => void refresh()}>Consultar autorização</button>
		{(status?.configured || link) && <button type="button" className="v2-btn" disabled={busy} onClick={() => void revoke()}>Cancelar autorização pendente</button>}
		{error && <p role="alert">{error}</p>}
	</section>;
}
