import { useCallback, useEffect, useId, useState } from "react";

type Member = {
	id: string;
	display_name: string;
	email: string;
	role: "owner" | "member";
	status: string;
	you: boolean;
	created_at: string;
};
type Invite = {
	id: string;
	email: string;
	role: string;
	status: string;
	expires_at: string;
	created_at: string;
};
type Roster = {
	role: "owner" | "member";
	members: Member[];
	invites: Invite[];
};

async function request<T>(url: string, body?: unknown): Promise<T> {
	const response = await fetch(url, {
		method: body === undefined ? "GET" : "POST",
		credentials: "same-origin",
		cache: "no-store",
		headers: body === undefined ? {} : { "Content-Type": "application/json" },
		body: body === undefined ? undefined : JSON.stringify(body),
	});
	const data = await response.json().catch(() => null);
	if (!response.ok)
		throw new Error(data?.error?.message || "Não foi possível concluir agora.");
	return data as T;
}

const dateLabel = (value: string) => {
	try {
		return new Date(value).toLocaleDateString("pt-BR", {
			day: "2-digit",
			month: "short",
		});
	} catch {
		return "";
	}
};

// Workspace membership is the only way into a workspace. Owners invite by the
// email of a Ciatto Account; the invite is accepted when that account signs in
// with a Core-verified email. Owners cannot be removed from here.
export function WorkspaceMembers() {
	const [roster, setRoster] = useState<Roster | null>(null);
	const [email, setEmail] = useState("");
	const emailId = useId();
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState("");
	const [notice, setNotice] = useState("");
	const load = useCallback(async () => {
		setRoster(await request<Roster>("/api/workspace/members"));
	}, []);
	useEffect(() => {
		void load().catch((e) =>
			setError(
				e instanceof Error
					? e.message
					: "Não foi possível carregar os membros.",
			),
		);
	}, [load]);
	const run = async (fn: () => Promise<void>) => {
		setBusy(true);
		setError("");
		setNotice("");
		try {
			await fn();
		} catch (e) {
			setError(
				e instanceof Error ? e.message : "Não foi possível concluir agora.",
			);
		} finally {
			setBusy(false);
		}
	};
	const invite = () =>
		run(async () => {
			const target = email.trim();
			if (!target) throw new Error("Informe o e-mail da Ciatto Account.");
			await request("/api/workspace/invites", { email: target });
			setEmail("");
			setNotice(
				`Convite registrado para ${target}. A pessoa entra ao acessar o AgentBot com esta Ciatto Account.`,
			);
			await load();
		});
	const revokeInvite = (item: Invite) =>
		run(async () => {
			await request(
				`/api/workspace/invites/${encodeURIComponent(item.id)}/revoke`,
				{},
			);
			await load();
		});
	const revokeMember = (item: Member) =>
		run(async () => {
			if (
				!window.confirm(
					`Remover ${item.display_name || item.email || "este membro"} do workspace? O acesso termina imediatamente.`,
				)
			)
				return;
			await request(
				`/api/workspace/members/${encodeURIComponent(item.id)}/revoke`,
				{},
			);
			await load();
		});
	const owner = roster?.role === "owner";
	return (
		<div className="v2-members-panel">
			<p className="v2-members-hint">
				Somente contas convidadas acessam este workspace. Criar uma Ciatto
				Account não dá acesso aos seus bots, conversas ou plugins.
				{owner
					? " Membros conversam com os bots; plugins e aprovações continuam exclusivos do dono."
					: ""}
			</p>
			{error ? (
				<div className="v2-members-error" role="alert">
					{error}
				</div>
			) : null}
			{notice ? (
				<p className="v2-members-hint" role="status">
					{notice}
				</p>
			) : null}
			{owner ? (
				<form
					className="v2-members-invite"
					onSubmit={(e) => {
						e.preventDefault();
						void invite();
					}}
				>
					<label htmlFor={emailId}>Convidar por e-mail</label>
					<div className="v2-members-invite-row">
						<input
							id={emailId}
							className="v2-input"
							type="email"
							autoComplete="email"
							autoCapitalize="none"
							spellCheck={false}
							required
							maxLength={254}
							value={email}
							onChange={(e) => setEmail(e.target.value)}
							placeholder="pessoa@empresa.com"
						/>
						<button
							type="submit"
							className="v2-icon-btn primary"
							disabled={busy || !email.trim()}
						>
							{busy ? "Enviando…" : "Convidar"}
						</button>
					</div>
				</form>
			) : null}
			<h3 className="v2-members-section-title">
				Membros {roster && <span>{roster.members.length}</span>}
			</h3>
			{!roster ? (
				<p className="v2-members-hint">Carregando…</p>
			) : (
				roster.members.map((item) => (
					<div className="v2-member-row" key={item.id}>
						<div className="v2-member-avatar" aria-hidden="true">
							{(item.display_name || item.email || "C")
								.trim()
								.slice(0, 1)
								.toUpperCase()}
						</div>
						<div className="v2-member-identity">
							<strong>
								{item.display_name || item.email || "Ciatto Account"}
								{item.you ? " (você)" : ""}
							</strong>
							<small>
								{item.role === "owner" ? "Dono" : "Membro"}
								{item.email ? ` · ${item.email}` : ""} · desde{" "}
								{dateLabel(item.created_at)}
							</small>
						</div>
						{owner && item.role !== "owner" ? (
							<button
								type="button"
								className="v2-mini-btn danger"
								disabled={busy}
								onClick={() => void revokeMember(item)}
							>
								Remover
							</button>
						) : null}
					</div>
				))
			)}
			{owner ? (
				<>
					<h3 className="v2-members-section-title">
						Convites pendentes {roster && <span>{roster.invites.length}</span>}
					</h3>
					{roster && roster.invites.length === 0 ? (
						<p className="v2-members-hint">Nenhum convite pendente.</p>
					) : (
						roster?.invites.map((item) => (
							<div className="v2-member-row v2-invite-row" key={item.id}>
								<div className="v2-member-identity">
									<strong>{item.email}</strong>
									<small>Expira em {dateLabel(item.expires_at)}</small>
								</div>
								<button
									type="button"
									disabled={busy}
									onClick={() => void revokeInvite(item)}
								>
									Cancelar convite
								</button>
							</div>
						))
					)}
				</>
			) : null}
		</div>
	);
}
