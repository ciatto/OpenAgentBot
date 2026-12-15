import { useEffect, useId, useRef, useState } from "react";
import { sideAsk } from "../../api";
import "./side-ask.css";

type QuickAnswer = {
  question: string;
  answer: string;
  model?: string;
};

export function SideAskDrawer({
  open,
  botId,
  channelId,
  threadId = "main",
  onClose,
  onUseAnswer,
}: {
  open: boolean;
  botId: string;
  channelId: string;
  threadId?: string;
  onClose: () => void;
  onUseAnswer?: (value: string) => void;
}) {
  const [question, setQuestion] = useState("");
  const [history, setHistory] = useState<QuickAnswer[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const requestGeneration = useRef(0);
  const scope = `${botId}:${channelId}:${threadId}`;
  const labelId = useId();
  const answersEnd = useRef<HTMLDivElement>(null);

  // Never show results from another workspace channel or a closed drawer.
  useEffect(() => {
    requestGeneration.current += 1;
    setQuestion("");
    setHistory([]);
    setError("");
    setBusy(false);
  }, [scope]);

  useEffect(() => {
    if (!open) requestGeneration.current += 1;
    return () => {
      requestGeneration.current += 1;
    };
  }, [open]);

  useEffect(() => {
    if (open && history.length) {
      answersEnd.current?.scrollIntoView?.({ behavior: "smooth", block: "nearest" });
    }
  }, [open, history.length]);

  if (!open) return null;

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    const clean = question.trim();
    if (!clean || busy || !botId || clean.length > 1200) return;
    const generation = ++requestGeneration.current;
    setBusy(true);
    setError("");
    // Two previous answers provide compact follow-up context but never
    // mutate the main chat, its thread ID or its message history.
    const previous = history.slice(-2).map((x) =>
      `Pergunta anterior: ${x.question}\nResposta anterior: ${x.answer.slice(0, 700)}`,
    ).join("\n\n");
    try {
      const res = await sideAsk({
        bot_id: botId,
        channel_id: channelId,
        thread_id: threadId,
        question: clean,
        context_excerpt: previous,
      });
      if (requestGeneration.current !== generation) return;
      if (!res.ephemeral || !res.answer?.trim()) {
        throw new Error("Resposta não confirmada. Tente novamente.");
      }
      setHistory((items) => [...items.slice(-5), {
        question: clean,
        answer: res.answer,
        model: res.model,
      }]);
      setQuestion("");
    } catch (cause) {
      if (requestGeneration.current !== generation) return;
      setError(cause instanceof Error ? cause.message : "Consulta indisponível.");
    } finally {
      if (requestGeneration.current === generation) setBusy(false);
    }
  };

  return (
    <section className="ciatto-sideask" aria-labelledby={labelId} role="region">
      <header className="ciatto-sideask-header">
        <div>
          <strong id={labelId}>Pergunta rápida</strong>
          <p>Conversa paralela. O histórico principal não é alterado.</p>
        </div>
        <button
          type="button"
          className="v2-mini-btn"
          aria-label="Fechar pergunta rápida"
          onClick={() => {
            requestGeneration.current += 1;
            setBusy(false);
            onClose();
          }}
        >Fechar</button>
      </header>
      <div className="ciatto-sideask-answers" aria-live="polite" aria-relevant="additions text">
        {history.length === 0 && (
          <p className="ciatto-sideask-placeholder">
            Consulte um detalhe sem interromper o trabalho do agente. Você pode
            fazer perguntas de acompanhamento e enviar respostas ao rascunho.
          </p>
        )}
        {history.map((entry, index) => (
          <article className="ciatto-sideask-entry" key={index}>
            <div className="ciatto-sideask-question">{entry.question}</div>
            <div className="ciatto-sideask-answer">{entry.answer}</div>
            <div className="ciatto-sideask-entry-actions">
              {entry.model && <small>Modelo: {entry.model}</small>}
              <button type="button" className="v2-mini-btn"
                onClick={() => { void navigator.clipboard?.writeText(entry.answer); }}
              >Copiar</button>
              {onUseAnswer && (
                <button type="button" className="v2-mini-btn"
                  onClick={() => onUseAnswer(entry.answer)}
                >Adicionar ao rascunho</button>
              )}
            </div>
          </article>
        ))}
        <div ref={answersEnd} />
      </div>
      {error && <div className="ciatto-sideask-error" role="alert">{error}</div>}
      <form onSubmit={submit} className="ciatto-sideask-form">
        <label className="ciatto-sideask-field">
          <span className="sr-only">Sua pergunta rápida</span>
          <textarea className="v2-input" aria-label="Sua pergunta rápida"
            rows={2} maxLength={1200}
            placeholder="Pergunte algo enquanto o agente trabalha..."
            value={question} onChange={(e) => setQuestion(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
                e.preventDefault();
                e.currentTarget.form?.requestSubmit();
              }
            }}
          />
        </label>
        <button type="submit" className="v2-icon-btn primary ciatto-sideask-send"
          disabled={busy || !question.trim() || !botId}>
          {busy ? "Consultando…" : "Perguntar"}
        </button>
      </form>
      {busy && <p className="ciatto-sideask-progress" role="status">Consultando sem interromper a conversa principal…</p>}
    </section>
  );
}
