import { useEffect, useRef, useState } from "react";
import { voiceClock, voicePause } from "./voice-session";
import { apiGet, apiPost } from "../../api";
import { Mascot } from "../../Mascot";
import { WorkspaceIcon } from "../shell/WorkspaceIcon";
import "./voice-call.css";

type VoiceEntry = { role: "user" | "assistant" | "system"; text: string };
type VoiceCapabilities = {
  premium_tts: boolean;
  premium_stt: boolean;
  provider: string;
  mode: "turn_based";
  synthetic_voice: boolean;
};
type Recognition = {
  lang: string;
  interimResults: boolean;
  onresult: ((event: { results: ArrayLike<ArrayLike<{ transcript: string }>> }) => void) | null;
  onerror: (() => void) | null;
  onend: (() => void) | null;
  start: () => void;
  stop: () => void;
};

function speechRecognitionConstructor():
  | (new () => Recognition)
  | undefined {
  if (typeof window === "undefined") return undefined;
  const w = window as unknown as {
    SpeechRecognition?: new () => Recognition;
    webkitSpeechRecognition?: new () => Recognition;
  };
  return w.SpeechRecognition || w.webkitSpeechRecognition;
}

function audioToBase64(blob: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onerror = () => reject(new Error("Falha ao ler o áudio."));
    reader.onload = () => {
      const result = String(reader.result || "");
      const pos = result.indexOf(",");
      if (pos < 0) reject(new Error("Áudio inválido."));
      else resolve(result.slice(pos + 1));
    };
    reader.readAsDataURL(blob);
  });
}

export function VoiceModal({
  open,
  botId,
  locale = "pt-BR",
  botName,
  preview = false,
  minimized = false,
  onMinimize,
  onOpenChat,
  onClose,
}: {
  open: boolean;
  botId: string;
  locale?: string;
  botName?: string;
  preview?: boolean;
  minimized?: boolean;
  onMinimize?: () => void;
  onOpenChat?: () => void;
  onClose: () => void;
}) {
  const [connected, setConnected] = useState(false);
  const [disconnected, setDisconnected] = useState(false);
  const [quality, setQuality] = useState<"premium" | "device" | "text">("premium");
  const [capabilities, setCapabilities] = useState<VoiceCapabilities | null>(null);
  const [status, setStatus] = useState("Aguardando conexão da chamada.");
  const [error, setError] = useState("");
  const [recording, setRecording] = useState(false);
  const [processing, setProcessing] = useState(false);
  const [transcriptInput, setTranscriptInput] = useState("");
  const [entries, setEntries] = useState<VoiceEntry[]>([]);
  const [needsPlayback, setNeedsPlayback] = useState(false);
  const [muted, setMuted] = useState(false);
  const [speaking, setSpeaking] = useState(false);
  const [elapsed, setElapsed] = useState(0);
  const [attempt, setAttempt] = useState(0);
  const [micPending, setMicPending] = useState(false);
  const [autoEnd, setAutoEnd] = useState(true);
  const microphoneOpening = useRef(false);
  const socketReady = useRef(false);
  const silenceTimer = useRef<number | null>(null);
  const audioContext = useRef<AudioContext | null>(null);
  const connectedAt = useRef(0);
  const pendingTurn = useRef(false);
  const micRequest = useRef(0);
  const playbackEpoch = useRef(0);
  const speechAbort = useRef<AbortController | null>(null);
  const recordTimeout = useRef<number | null>(null);
  const conversationLog = useRef<HTMLDivElement | null>(null);
  useEffect(() => {
    if (!connected) return;
    const update = () => setElapsed(Math.floor((Date.now() - connectedAt.current) / 1000));
    update();
    const timer = window.setInterval(update, 1000);
    return () => window.clearInterval(timer);
  }, [connected]);
  useEffect(() => {
    if (!minimized && conversationLog.current) conversationLog.current.scrollTop = conversationLog.current.scrollHeight;
  }, [entries, minimized]);
  const wsRef = useRef<WebSocket | null>(null);
  const streamRef = useRef<MediaStream | null>(null);
  const recorderRef = useRef<MediaRecorder | null>(null);
  const recognitionRef = useRef<Recognition | null>(null);
  const audioRef = useRef<HTMLAudioElement | null>(null);
  const audioURL = useRef<string | null>(null);
  const connectionEpoch = useRef(0);
  const qualityRef = useRef(quality);
  const capsRef = useRef(capabilities);
  const mutedRef = useRef(muted);

  useEffect(() => { qualityRef.current = quality; }, [quality]);
  useEffect(() => { capsRef.current = capabilities; }, [capabilities]);
  useEffect(() => { mutedRef.current = muted; }, [muted]);

  const cleanupAudio = () => {
    playbackEpoch.current++;
    speechAbort.current?.abort();
    speechAbort.current = null;
    if (audioRef.current) {
      audioRef.current.onended = audioRef.current.onerror = audioRef.current.onplaying = null;
      audioRef.current.pause();
    }
    setSpeaking(false);
    audioRef.current = null;
    if (audioURL.current) URL.revokeObjectURL(audioURL.current);
    audioURL.current = null;
    if (typeof window !== "undefined") window.speechSynthesis?.cancel();
    setNeedsPlayback(false);
  };

  const stopSilenceMonitor = () => {
    if (silenceTimer.current !== null) window.clearInterval(silenceTimer.current);
    silenceTimer.current = null;
    if (audioContext.current) void audioContext.current.close().catch(() => {});
    audioContext.current = null;
  };

  const cleanupMicrophone = () => {
    stopSilenceMonitor();
    microphoneOpening.current = false;
    micRequest.current++;
    setMicPending(false);
    if (recordTimeout.current !== null) window.clearTimeout(recordTimeout.current);
    recordTimeout.current = null;
    const recognition = recognitionRef.current;
    recognitionRef.current = null;
    if (recognition) {
      recognition.onresult = recognition.onerror = recognition.onend = null;
      try { recognition.stop(); } catch { /* already stopped */ }
    }
    const rec = recorderRef.current;
    if (rec) {
      rec.onstop = rec.onerror = rec.ondataavailable = null;
      if (rec.state === "recording") rec.stop();
    }
    recorderRef.current = null;
    streamRef.current?.getTracks().forEach((track) => track.stop());
    streamRef.current = null;
    setRecording(false);
  };

  const speakReply = async (text: string, epoch: number) => {
    if (mutedRef.current || qualityRef.current === "text") return;
    cleanupAudio();
    const playback = playbackEpoch.current;
    const current = () => connectionEpoch.current === epoch && playbackEpoch.current === playback && !mutedRef.current;
    if (qualityRef.current === "device") {
      if ("speechSynthesis" in window) {
        const utt = new SpeechSynthesisUtterance(text.slice(0, 1600));
        utt.lang = locale;
        utt.rate = 0.98;
        utt.onstart = () => { if (current()) setSpeaking(true); };
        utt.onend = utt.onerror = () => { if (current()) { setSpeaking(false); setStatus("Pronto para ouvir você."); } };
        window.speechSynthesis.speak(utt);
      } else setError("Este navegador não oferece voz do dispositivo.");
      return;
    }
    if (!capsRef.current?.premium_tts) {
      setStatus("Voz natural premium não configurada. Resposta disponível em texto.");
      return;
    }
    try {
      setStatus("Preparando voz natural…");
      const controller = new AbortController();
      speechAbort.current = controller;
      const response = await fetch("/api/voice/speech", {
        signal: controller.signal,
        method: "POST", credentials: "same-origin", cache: "no-store",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ text: text.slice(0, 1600) }),
      });
      if (!response.ok) throw new Error("Não foi possível sintetizar a voz.");
      const blob = await response.blob();
      if (!current()) return;
      const objectURL = URL.createObjectURL(blob);
      audioURL.current = objectURL;
      const audio = new Audio(objectURL);
      audioRef.current = audio;
      audio.onplaying = () => { if (current()) { setSpeaking(true); setNeedsPlayback(false); setStatus("Agente falando…"); } };
      audio.onerror = () => { if (current()) { setSpeaking(false); setError("Falha na reprodução. Resposta disponível em texto."); } };
      audio.onended = () => {
        if (!current()) return;
        setSpeaking(false);
        setStatus("Pronto para ouvir você.");
        setNeedsPlayback(false);
      };
      await audio.play().catch(() => {
        if (!current()) return;
        setNeedsPlayback(true);
        setStatus("Toque em Ouvir para reproduzir a resposta.");
      });
    } catch (cause) {
      if (current()) {
        setError(cause instanceof Error ? cause.message : "Voz indisponível.");
        setStatus("Resposta em texto disponível.");
      }
    }
  };

  useEffect(() => {
    const epoch = ++connectionEpoch.current;
    if (!open || preview || typeof window === "undefined") return;
    setConnected(false);
    setDisconnected(false);
    socketReady.current = false;
    setError("");
    pendingTurn.current = false;
    setProcessing(false);
    capsRef.current = null;
    setCapabilities(null);
    setStatus("Conectando ao agente…");
    void apiGet<VoiceCapabilities>("/api/voice/capabilities").then((caps) => {
      if (epoch === connectionEpoch.current) {
        capsRef.current = caps;
        setCapabilities(caps);
        if (!caps.premium_tts && qualityRef.current === "premium") {
          const fallback = typeof window.speechSynthesis !== "undefined" ? "device" : "text";
          qualityRef.current = fallback;
          setQuality(fallback);
        }
      }
    }).catch(() => {
      if (epoch === connectionEpoch.current) {
        const fallback = typeof window.speechSynthesis !== "undefined" ? "device" : "text";
        if (qualityRef.current === "premium") { qualityRef.current = fallback; setQuality(fallback); }
        setError("Voz premium indisponível. Use a voz do dispositivo ou texto.");
      }
    });
    const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
    const ws = new WebSocket(
      `${proto}//${window.location.host}/api/voice/session?bot_id=${encodeURIComponent(botId)}&locale=${encodeURIComponent(locale)}`,
    );
    wsRef.current = ws;
    const heartbeat = window.setInterval(() => {
      if (epoch === connectionEpoch.current && ws.readyState === WebSocket.OPEN) {
        try { ws.send(JSON.stringify({type:"ping"})); } catch { ws.close(); }
      }
    }, 30000);
    ws.onopen = () => {
      if (epoch !== connectionEpoch.current) return;
      setStatus("Conectando ao agente…");
    };
    ws.onmessage = (ev) => {
      if (epoch !== connectionEpoch.current) return;
      try {
        const msg = JSON.parse(String(ev.data)) as { type: string; text?: string; message?: string; bot_id?: string };
        if (msg.type === "ready") {
          if (msg.bot_id !== botId) { setError("Agente da chamada não corresponde ao selecionado."); ws.close(); return; }
          if (socketReady.current) return;
          socketReady.current = true;
          connectedAt.current = Date.now();
          setConnected(true);
          setStatus("Pronto para conversar.");
        } else if (msg.type === "assistant_reply" && msg.text?.trim() && pendingTurn.current) {
          pendingTurn.current = false;
          setEntries((items) => [...items.slice(-99), { role: "assistant", text: msg.text! }]);
          setProcessing(false);
          setStatus("Resposta recebida.");
          void speakReply(msg.text, epoch);
        } else if (msg.type === "error") {
          setProcessing(false);
          pendingTurn.current = false;
          setError(msg.message || "Não foi possível responder nesta chamada.");
          setStatus("Pronto para tentar novamente.");
        }
      } catch {
        setError("Mensagem de voz inválida.");
      }
    };
    ws.onclose = () => {
      if (epoch !== connectionEpoch.current) return;
      setConnected(false);
      setProcessing(false);
      pendingTurn.current = false;
      socketReady.current = false;
      cleanupMicrophone();
      cleanupAudio();
      setDisconnected(true);
      setStatus("Chamada desconectada. Reconecte para continuar.");
    };
    ws.onerror = () => {
      if (epoch !== connectionEpoch.current) return;
      setConnected(false);
      socketReady.current = false;
      setDisconnected(true);
      setError("Falha na conexão. Reconecte para continuar.");
      ws.close();
    };
    return () => {
      connectionEpoch.current += 1;
      socketReady.current = false;
      window.clearInterval(heartbeat);
      ws.onopen = ws.onmessage = ws.onclose = ws.onerror = null;
      ws.close();
      wsRef.current = null;
      cleanupMicrophone();
      cleanupAudio();
    };
  }, [open, botId, locale, preview, attempt]);

  if (!open) return null;

  const sendTranscript = (value: string) => {
    const text = value.trim();
    if (!text || pendingTurn.current) return false;
    if (new TextEncoder().encode(text).length > 4800) {
      setError("Mensagem muito longa. Envie uma parte por vez.");
      return false;
    }
    const socket = wsRef.current;
    if (!socketReady.current || !socket || socket.readyState !== WebSocket.OPEN) {
      setError("Chamada desconectada; a fala não foi enviada.");
      return false;
    }
    try { socket.send(JSON.stringify({ type: "transcript", text, locale })); }
    catch { setError("Não foi possível enviar. Tente novamente."); return false; }
    pendingTurn.current = true;
    cleanupAudio();
    setError("");
    setEntries((items) => [...items.slice(-99), { role: "user", text }]);
    setProcessing(true);
    setStatus("Agente preparando resposta…");
    return true;
  };

  const toggleMicrophone = async () => {
    if (recording) {
      if (recorderRef.current?.state === "recording") recorderRef.current.stop();
      else recognitionRef.current?.stop();
      return;
    }
    if (!connected || preview || processing || micPending || pendingTurn.current || streamRef.current || recognitionRef.current || microphoneOpening.current) return;
    setError("");
    cleanupAudio();
    const epoch = connectionEpoch.current;
    const request = ++micRequest.current;

    if (capabilities?.premium_stt && navigator.mediaDevices?.getUserMedia &&
        typeof MediaRecorder !== "undefined") {
      microphoneOpening.current = true;
      setMicPending(true);
      try {
        const stream = await navigator.mediaDevices.getUserMedia({
          audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true },
        });
        if (epoch !== connectionEpoch.current || request !== micRequest.current) {
          stream.getTracks().forEach((track) => track.stop());
          return;
        }
        microphoneOpening.current = false;
        setMicPending(false);
        streamRef.current = stream;
        const mime = MediaRecorder.isTypeSupported("audio/webm;codecs=opus")
          ? "audio/webm;codecs=opus"
          : MediaRecorder.isTypeSupported("audio/mp4") ? "audio/mp4" : "";
        const recorder = new MediaRecorder(stream, mime ? { mimeType: mime } : undefined);
        recorderRef.current = recorder;
        const parts: BlobPart[] = [];
        recorder.ondataavailable = (event) => {
          if (event.data.size) parts.push(event.data);
        };
        recorder.onerror = () => {
          if (epoch === connectionEpoch.current && request === micRequest.current) {
            cleanupMicrophone();
            setError("Falha na gravação. Tente novamente.");
            setStatus("Pronto para conversar.");
          }
        };
        recorder.onstop = () => {
          stopSilenceMonitor();
          if (recordTimeout.current !== null) window.clearTimeout(recordTimeout.current);
          recordTimeout.current = null;
          stream.getTracks().forEach((track) => track.stop());
          streamRef.current = null;
          recorderRef.current = null;
          setRecording(false);
          if (epoch !== connectionEpoch.current || request !== micRequest.current) return;
          if (!parts.length) { setStatus("Pronto para conversar."); return; }
          const blob = new Blob(parts, { type: mime || recorder.mimeType });
          if (blob.size > 4 * 1024 * 1024) {
            setError("Gravação muito longa. Tente uma frase mais curta.");
            setStatus("Pronto para conversar.");
            return;
          }
          setProcessing(true);
          setStatus("Reconhecendo o áudio…");
          void audioToBase64(blob).then((encoded) => {
            if (epoch !== connectionEpoch.current || request !== micRequest.current) throw new Error("Cancelled");
            return apiPost<{ transcript: string }>("/api/voice/transcribe", {
              audio_base64: encoded,
              mime_type: blob.type.split(";")[0],
            });
          }).then((result) => {
            if (epoch === connectionEpoch.current && request === micRequest.current) {
              if (!sendTranscript(result.transcript)) setProcessing(false);
            }
          }).catch(() => {
            if (epoch === connectionEpoch.current && request === micRequest.current) {
              setProcessing(false);
              setError("Não foi possível transcrever a fala.");
              setStatus("Pronto para conversar.");
            }
          });
        };
        recorder.start(250);
        recordTimeout.current = window.setTimeout(() => {
          if (recorderRef.current === recorder && recorder.state === "recording") recorder.stop();
        }, 30000);
        setRecording(true);
        if (autoEnd && typeof AudioContext !== "undefined") {
          try {
            const context = new AudioContext();
            audioContext.current = context;
            const analyser = context.createAnalyser();
            analyser.fftSize = 512;
            context.createMediaStreamSource(stream).connect(analyser);
            const samples = new Float32Array(analyser.fftSize);
            let pause: {heard:boolean;quietSince:number|null} = {heard:false,quietSince:null};
            silenceTimer.current = window.setInterval(() => {
              if (recorder.state !== "recording" || context.state !== "running") return;
              analyser.getFloatTimeDomainData(samples);
              const rms = Math.sqrt(samples.reduce((sum, value) => sum + value * value, 0) / samples.length);
              const next = voicePause(pause, rms, performance.now());
              pause = next;
              if (next.complete) recorder.stop();
            }, 100);
            void context.resume().catch(() => {});
          } catch { stopSilenceMonitor(); }
        }
        setStatus(silenceTimer.current !== null ? "Ouvindo… fale e faça uma pausa, ou envie manualmente." : "Ouvindo… toque novamente para enviar.");
      } catch {
        if (epoch === connectionEpoch.current && request === micRequest.current) {
          setError("Microfone bloqueado. Libere a permissão do navegador.");
          cleanupMicrophone();
        }
      }
      return;
    }

    const Ctor = speechRecognitionConstructor();
    if (!Ctor) {
      setError("Reconhecimento de fala indisponível. Use o campo de texto ou configure o serviço premium.");
      return;
    }
    try {
      const recognition = new Ctor();
      recognition.lang = locale;
      recognition.interimResults = false;
      recognition.onresult = (event) => {
        const text = Array.from(event.results).map((item) => item[0]?.transcript || "").join(" ").trim();
        if (epoch === connectionEpoch.current && request === micRequest.current && text) sendTranscript(text);
      };
      recognition.onerror = () => {
        if (epoch === connectionEpoch.current) setError("O navegador não reconheceu a fala.");
      };
      recognition.onend = () => {
        if (epoch === connectionEpoch.current && request === micRequest.current) {
          setRecording(false);
          if (!pendingTurn.current) setStatus("Pronto para conversar.");
        }
        if (recognitionRef.current === recognition) recognitionRef.current = null;
      };
      recognitionRef.current = recognition;
      recognition.start();
      setRecording(true);
      setStatus("Ouvindo pelo reconhecimento do navegador…");
    } catch {
      setError("Não foi possível abrir o microfone.");
      setRecording(false);
    }
  };

  const busy = processing || micPending;
  const canSpeak = connected && !preview && !busy;
  const identity = botName || "Agente";
  const callStatus = preview ? "Prévia · sem conexão" : status;
  const handleMute = () => {
    const next = !mutedRef.current;
    mutedRef.current = next;
    setMuted(next);
    if (next) cleanupAudio();
  };
  const microphone = (
    <button type="button" className={`voice-control ${recording ? "voice-recording" : ""}`}
      aria-label={recording ? "Enviar fala gravada" : "Falar com " + identity}
      aria-pressed={recording} disabled={!canSpeak}
      onClick={() => { void toggleMicrophone(); }}>
      <WorkspaceIcon name="mic" size={19} />
      <span>{recording ? "Enviar fala" : micPending ? "Permissão…" : "Falar"}</span>
    </button>
  );
  return (
    <section className={`agentbot-voice-dock ${minimized ? "is-minimized" : "is-expanded"}`}
      aria-label="Voz em Tempo Real" data-recording={recording}>
      <header className="voice-dock-header">
        <div className="voice-dock-avatar">
          <Mascot seed={botId} compact={minimized} trackAttention={false}
            state={recording ? "listening" : speaking ? "speaking" : processing ? "thinking" : "idle"} />
        </div>
        <div className="voice-dock-identity">
          <strong>{identity}</strong>
          <span className="voice-dock-status">
            <span className={`voice-status-dot ${connected ? "is-live" : ""}`} />
            {connected && <span aria-hidden="true">{voiceClock(elapsed)} · </span>}<span role="status">{callStatus}</span>
          </span>
        </div>
        {onMinimize && <button type="button" className="voice-square" aria-expanded={!minimized}
          aria-label={minimized ? "Expandir chamada" : "Minimizar chamada"} onClick={onMinimize}>
          <WorkspaceIcon name={minimized ? "panel" : "chevron"} size={18} />
        </button>}
      </header>
      <div className="voice-dock-body" hidden={minimized}>
        <div className="voice-dock-context">
          <span>Chamada com IA · por turnos</span>
          {onOpenChat && <button type="button" className="voice-text-button" onClick={onOpenChat}>Abrir chat do agente</button>}
        </div>
        <div ref={conversationLog} className="voice-conversation" role="log" aria-label="Transcrição da chamada" aria-live="polite">
          {entries.length === 0 && <p>Fale ou escreva para {identity}. Você pode continuar usando o workspace enquanto conversa.</p>}
          {entries.map((entry, index) => (
            <div key={index} className={`voice-entry ${entry.role}`}>
              <strong>{entry.role === "user" ? "Você" : entry.role === "system" ? "Sessão" : identity}</strong>
              <span>{entry.text}</span>
            </div>
          ))}
          {processing && <span className="voice-thinking">Preparando resposta…</span>}
        </div>
        <form className="voice-composer" onSubmit={(event) => {
          event.preventDefault();
          if (!recording && !busy && sendTranscript(transcriptInput)) setTranscriptInput("");
        }}>
          <input className="v2-input" aria-label={"Mensagem para " + identity + " na chamada"}
            placeholder={"Escreva para " + identity + "…"} value={transcriptInput}
            disabled={preview} onChange={(event) => setTranscriptInput(event.target.value)} />
          <button type="submit" className="v2-icon-btn primary"
            disabled={preview || !connected || busy || recording || !transcriptInput.trim()}>Enviar</button>
        </form>
        <details className="voice-settings">
          <summary>Configurações de áudio</summary>
          <label>Voz da resposta
            <select className="v2-input" value={quality} disabled={recording || micPending}
              onChange={(event) => {
                const next = event.target.value as "premium" | "device" | "text";
                qualityRef.current = next;
                setQuality(next);
                cleanupAudio();
              }}>
              <option value="premium" disabled={!capabilities?.premium_tts}>Voz premium{capabilities?.premium_tts ? "" : " · indisponível"}</option>
              <option value="device">Voz do dispositivo</option>
              <option value="text">Apenas texto</option>
            </select>
          </label>
          <label className="voice-auto-end"><input type="checkbox" checked={autoEnd} disabled={recording || micPending}
            onChange={event => setAutoEnd(event.target.checked)} /> Enviar ao concluir a frase (voz premium)</label>
          <p>Microfone ativado apenas por você. O reconhecimento do navegador ou o provedor configurado pode processar seu áudio. O texto desta sessão é separado do histórico normal do chat.</p>
        </details>
      </div>
      {error && <p role="alert" className="voice-dock-error">{error}</p>}
      <footer className="voice-dock-controls">
        {disconnected && !preview ? <button type="button" className="voice-control" onClick={() => {
          setDisconnected(false);
          setEntries(items => [...items.slice(-99), {role:"system",text:"Nova conexão: o contexto anterior não foi recuperado."}]);
          setAttempt(n => n + 1);
        }}>Reconectar</button> : microphone}
        <button type="button" className="voice-control" aria-pressed={muted} onClick={handleMute}>
          {muted ? "Ativar som" : "Silenciar som"}
        </button>
        {needsPlayback && <button type="button" className="voice-control"
          onClick={() => { void audioRef.current?.play().catch(() => setError("Não foi possível reproduzir.")); }}>Ouvir</button>}
        <button type="button" className="voice-control voice-hangup" onClick={() => {
          connectionEpoch.current++;
          socketReady.current = false;
          cleanupMicrophone();
          cleanupAudio();
          wsRef.current?.close();
          onClose();
        }} aria-label="Encerrar chamada">
          <WorkspaceIcon name="phone" size={18} /><span>Encerrar</span>
        </button>
      </footer>
    </section>
  );
}
