import { expect, it } from "vitest";
import { portugueseHangUp } from "./pt-hang-up.ts";
import { LiveTranscript } from "./live-call.ts";

const request = "Pode desligar, tá? A conversa, a chamada";
it("accepts a final direct request, including after a long answer", () => {
  for (const text of [request, "Pode desligar.", "Desliga a ligação", "Encerre esta chamada, por favor.",
    "Encerrar o assunto fica para depois. ".repeat(60) + request, "Pode desligar. Pode desligar."]) {
    expect(portugueseHangUp(text), text).toBe(true);
  }
});
it("rejects negations, speech about the command, other devices and unrelated endings", () => {
  for (const text of ["Não pode desligar", "Não. Pode desligar?", "Se eu disser pode desligar", "Ele disse. Pode desligar.",
    "Quando eu falar que você tem que desligar, você precisa saber desligar", "Repita: pode desligar", "“Pode desligar”",
    "Pode desligar a TV?", "O computador travou. Pode desligar?", "Pode desligar a chamada com o João amanhã?",
    "Pode encerrar o processo", "Pode desligar, ou melhor, não", "tchau", "Pode desligar a chamada se quiser"]) {
    expect(portugueseHangUp(text), text).toBe(false);
  }
});
it("requires the complete and echo-filtered transcripts and consumes a request once", () => {
  for (const [prefix, speech, expected] of [["", request, true], ["Não ", "pode desligar", false], [request, "", false]] as const) {
    const transcript = new LiveTranscript();
    transcript.addOutput(100, 200);
    transcript.addInput(prefix, 110, 170);
    transcript.addInput(speech, 2000, 2200);
    const heard = transcript.takeRequestParts(2300);
    expect(portugueseHangUp(heard.text) && portugueseHangUp(heard.withoutEcho)).toBe(expected);
    expect(transcript.takeRequestParts(2500).text).toBe("");
  }
});
