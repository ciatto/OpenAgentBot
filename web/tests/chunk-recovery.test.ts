import { describe, expect, it } from "bun:test";
import { CHUNK_RELOAD_KEY, isMissingClientChunk, recoverMissingClientChunk } from "../src/sdk/chunk-recovery";

describe("old-tab chunk recovery after CIATTO Bot deploy", () => {
  it("recognizes missing Vite and Webpack chunks, but not unrelated crashes", () => {
    expect(isMissingClientChunk(new TypeError("Failed to fetch dynamically imported module: https://bot.ciatto.app/assets/ProvidersPanel-80e55bcd.js"))).toBe(true);
    expect(isMissingClientChunk(new Error("Importing a module script failed."))).toBe(true);
    expect(isMissingClientChunk(new Error("Loading chunk 304 failed."))).toBe(true);
    expect(isMissingClientChunk(new Error("Error loading dynamically imported module"))).toBe(true);
    expect(isMissingClientChunk(new Error("Cannot read properties of undefined"))).toBe(false);
    expect(isMissingClientChunk(undefined)).toBe(false);
  });

  it("reloads once per tab and stops a loop within the safety window", () => {
    const store = new Map<string,string>();
    const storage = {
      getItem: (key: string) => store.get(key) ?? null,
      setItem: (key: string, value: string) => { store.set(key, value); },
    };
    let reloads = 0;
    const broken = new TypeError("Failed to fetch dynamically imported module: /assets/ProvidersPanel-old.js");
    const reload = () => { reloads++; };
    expect(recoverMissingClientChunk(broken, storage, reload, 1000)).toBe(true);
    expect(store.get(CHUNK_RELOAD_KEY)).toBe("1000");
    expect(recoverMissingClientChunk(broken, storage, reload, 2000)).toBe(false);
    expect(reloads).toBe(1);
    expect(recoverMissingClientChunk(broken, storage, reload, 130001)).toBe(true);
    expect(reloads).toBe(2);
  });

  it("does not auto-reload a genuine runtime error or when session storage is disabled", () => {
    let reloads = 0;
    const reload = () => { reloads++; };
    const error = new Error("Cannot read properties of undefined");
    const storage = { getItem: (_: string) => null, setItem: (_: string, __: string) => {} };
    expect(recoverMissingClientChunk(error, storage, reload, 1000)).toBe(false);
    expect(recoverMissingClientChunk(new Error("Failed to fetch dynamically imported module"), null, reload, 1000)).toBe(false);
    expect(recoverMissingClientChunk(null, {
      getItem: (_: string): string => { throw new Error("disabled"); },
      setItem: (_: string, __: string) => {},
    }, reload, 1000, true)).toBe(false);
    expect(reloads).toBe(0);
  });
});
