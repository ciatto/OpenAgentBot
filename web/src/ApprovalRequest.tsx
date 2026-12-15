export type ApprovalIntent = {
	request?: unknown;
	request_preview?: string;
	fingerprint?: string;
};

export function hasReviewableRequest(approval: ApprovalIntent): boolean {
	return (
		!!approval.fingerprint &&
		!!approval.request &&
		typeof approval.request === "object" &&
		!Array.isArray(approval.request) &&
		Object.keys(approval.request).length > 0
	);
}

export function ApprovalRequest({ approval }: { approval: ApprovalIntent }) {
	if (!hasReviewableRequest(approval))
		return (
			<p role="alert" className="cb-error">
				Detalhes indisponíveis. Atualize antes de aprovar esta operação.
			</p>
		);
	return (
		<div className="cb-approval-request">
			<strong>Operação solicitada</strong>
			<p className="cb-hint">
				Confira o destino e os argumentos. Segredos são ocultados pelo servidor.
				A autorização vale para esta operação exata.
			</p>
			<pre aria-label="Argumentos da operação">
				{approval.request_preview || JSON.stringify(approval.request, null, 2)}
			</pre>
			<small>
				Identificador da operação: <code>{approval.fingerprint}</code>
			</small>
		</div>
	);
}
