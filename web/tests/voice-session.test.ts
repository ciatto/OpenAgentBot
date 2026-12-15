import { expect, test } from "bun:test";
import { openVoiceSession, voiceSessionAllowed, voiceClock, voicePause } from "../src/features/voice/voice-session";

const first = {workspaceId:"fixture-workspace", botId:"agent-a", botName:"Agent A", locale:"pt-BR"};
test("navigation and a second phone action do not retarget an existing call", () => {
 const active = openVoiceSession(null, first);
 const minimized = {...active, minimized:true};
 const other = {...first, botId:"agent-b", botName:"Agent B"};
 expect(openVoiceSession(minimized, other)).toEqual(active);
 expect(openVoiceSession(null,other).botId).toBe("agent-b");
});
test("workspace, agent removal and auth boundaries close the session", () => {
 const session = openVoiceSession(null,first);
 expect(voiceSessionAllowed(session,first.workspaceId,["agent-a","agent-b"],false)).toBe(true);
 expect(voiceSessionAllowed(session,"other-workspace",["agent-a"],false)).toBe(false);
 expect(voiceSessionAllowed(session,first.workspaceId,["agent-b"],false)).toBe(false);
 expect(voiceSessionAllowed(session,first.workspaceId,["agent-a"],true)).toBe(false);
 expect(voiceSessionAllowed(null,first.workspaceId,["agent-a"],false)).toBe(false);
});
test("duration remains readable after navigation", () => {
 expect(voiceClock(0)).toBe("00:00");
 expect(voiceClock(3675)).toBe("61:15");
 expect(voiceClock(-1)).toBe("00:00");
});
test("turn-end detection waits for speech and a sustained pause", () => {
 const initial = {heard:false,quietSince:null};
 expect(voicePause(initial,0,5000).complete).toBe(false);
 const heard = voicePause(initial,0.06,100);
 const quiet = voicePause(heard,0.001,200);
 expect(voicePause(quiet,0.001,1699).complete).toBe(false);
 expect(voicePause(quiet,0.001,1700).complete).toBe(true);
 const resumed = voicePause(quiet,0.08,1200);
 expect(voicePause(resumed,0,1800).complete).toBe(false);
});
