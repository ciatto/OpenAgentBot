const REQUEST = /^(?:(?:ok|obrigad[oa]|valeu|entao|agora|por favor|pronto|tchau) ){0,4}(?:(?:voce )?pode (?:desligar|encerrar|finalizar)|desligue|desliga|encerre|encerra|finalize|finaliza)(?: (?:agora|ta|por favor))?(?: (?:a|essa|esta|nossa) (?:chamada|ligacao|conversa)){0,2}(?: (?:agora|ta|por favor|obrigad[oa]|tchau)){0,3}$/;
const CONTEXT = /\b(?:nao|nunca|nem|se|quando|caso|talvez|exemplo|frase|comando|repita|disse|diga|falou|ouvi|escreva|citar|hipotese|pudesse|poderia|significa|falasse|pedir|falar|perguntou|pergunta|exemplificar|hipotetico|imagina|imagine|digite|escreveu|repetir|escutei|responda|traduzir|traduza)\b/;

/** Only a complete, direct request in the final sentence of a user's voice transcript. */
export function portugueseHangUp(text: string): boolean {
  const speech = text.normalize("NFD").replace(/\p{M}/gu, "").toLowerCase().trim();
  if (/["'“”‘’«»]/.test(speech)) return false;
  const words = speech.replace(/[,!?.\s]+/g, " ").trim();
  const direct = (line: string) => REQUEST.test(line) && (/\b(?:desliga|desligue|desligar)\b/.test(line) || /\b(?:chamada|ligacao|conversa)\b/.test(line));
  if (direct(words)) return true;
  const parts = speech.split(/[.!?]+\s+/);
  for (const count of [1, 2]) {
    if (parts.length <= count) break;
    const tail = parts.slice(-count).join(" ").replace(/[,!?.\s]+/g, " ").trim();
    const previous = parts.at(-count - 1)!.trim();
    if (direct(tail) && !CONTEXT.test(previous) && !/\b(?:tv|luz|computador|aparelho|celular|monitor|ar condicionado)\b/.test(previous)) return true;
  }
  return false;
}
