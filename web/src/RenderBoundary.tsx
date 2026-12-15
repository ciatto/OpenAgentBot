import { Component, type ReactNode } from "react";
import { isMissingClientChunk, recoverBrowserChunk } from "./sdk/chunk-recovery";

export class RenderBoundary extends Component<
  { children: ReactNode; compact?: boolean },
  { failed: boolean; stale: boolean }
> {
  state = { failed: false, stale: false };

  static getDerivedStateFromError(error: unknown) {
    return { failed: true, stale: isMissingClientChunk(error) };
  }

  componentDidCatch(error: Error) {
    if (this.state.stale) recoverBrowserChunk(error);
  }

  render() {
    if (!this.state.failed) return this.props.children;
    return (
      <section className="v2-render-recovery" role="alert">
        <strong>
          {this.state.stale
            ? "O CIATTO Bot foi atualizado."
            : this.props.compact
              ? "Não foi possível exibir esta mensagem."
              : "Não foi possível carregar esta tela."}
        </strong>
        <p>
          {this.state.stale
            ? "Uma parte da interface ainda estava na versão anterior. Recarregue para usar a versão atual, sem perder o histórico."
            : "O histórico não foi removido. Recarregue a interface para tentar novamente."}
        </p>
        <button type="button" onClick={() => window.location.reload()}>
          Recarregar
        </button>
      </section>
    );
  }
}
