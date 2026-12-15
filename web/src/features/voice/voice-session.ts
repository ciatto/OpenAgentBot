export type VoiceSession = {
 workspaceId: string;
 botId: string;
 botName: string;
 locale: string;
 minimized: boolean;
};

export function openVoiceSession(current: VoiceSession | null, target: Omit<VoiceSession, "minimized">): VoiceSession {
 // A call belongs to its original participant, not the active chat.
 if (current && current.workspaceId === target.workspaceId) return {...current, minimized: false};
 return {...target, minimized: false};
}

export function voiceSessionAllowed(session: VoiceSession | null, workspaceId: string, botIds: readonly string[], authRequired: boolean): session is VoiceSession {
 return !!session && !authRequired && session.workspaceId === workspaceId && botIds.includes(session.botId);
}

export function voiceClock(seconds: number): string {
 const s = Math.max(0, Math.floor(seconds));
 return [Math.floor(s / 60), s % 60].map(n => String(n).padStart(2,"0")).join(":");
}

// A quiet room alone never submits a turn. After speech is detected,
// a sustained pause ends only the current explicitly opened capture.
export function voicePause(previous: {heard: boolean; quietSince: number | null}, rms: number, now: number) {
 if (rms >= 0.025) return {heard: true, quietSince: null, complete: false};
 const quietSince = previous.heard ? (previous.quietSince ?? now) : null;
 return {heard: previous.heard, quietSince, complete: quietSince !== null && now - quietSince >= 1500};
}
