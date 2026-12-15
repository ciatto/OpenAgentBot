// Recover an outdated tab that still requests a lazy Vite chunk from a previous deploy.
export const CHUNK_RELOAD_KEY = "ciatto-bot:chunk-reloaded-at";
const RELOAD_GUARD_MS = 120_000;

export function isMissingClientChunk(error: unknown): boolean {
  const message = error instanceof Error ? error.name + ": " + error.message : typeof error === "string" ? error : "";
  return /(?:chunkloaderror|loading (?:css )?chunk [\w-]+ failed|failed to fetch dynamically imported module|error loading dynamically imported module|importing a module script failed|failed to load module script)/i.test(message);
}

export function recoverMissingClientChunk(
  error: unknown,
  storage: Pick<Storage, "getItem" | "setItem"> | null,
  reload: () => void,
  now: number,
  force = false,
): boolean {
  if (!force && !isMissingClientChunk(error)) return false;
  // Without persistent per-tab state, do not risk an infinite reload loop.
  if (!storage) return false;
  try {
    const last = Number(storage.getItem(CHUNK_RELOAD_KEY) || "0");
    if (Number.isFinite(last) && last > 0 && now >= last && now - last < RELOAD_GUARD_MS) return false;
    storage.setItem(CHUNK_RELOAD_KEY, String(now));
    reload();
    return true;
  } catch {
    // Manual reload button remains available if browser storage is blocked.
    return false;
  }
}

export function recoverBrowserChunk(error: unknown, force = false): boolean {
  try {
    return recoverMissingClientChunk(error, window.sessionStorage, () => window.location.reload(), Date.now(), force);
  } catch {
    return false;
  }
}
