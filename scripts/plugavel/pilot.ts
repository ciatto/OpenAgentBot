// Prepare a bot-scoped stdio entry. No config writes, subprocesses or network.
import { isAbsolute } from "node:path";

export function frameEntry(command: string, runsOn: { environmentId: string; label: string }, bot: string) {
  if (!isAbsolute(command) || command.length > 1024 || /[\x00-\x1f]/.test(command))
    throw new Error("Expected an absolute executable path on the lending Mac");
  if (![bot, runsOn?.environmentId].every(id => typeof id === "string" && /^[\w-]{1,128}$/.test(id))
      || typeof runsOn.label !== "string" || !runsOn.label.trim() || runsOn.label.length > 120)
    throw new Error("A specific bot and a registered computer are required");
  return { command, args: ["--mcp-frame"], env: {}, enabled: true, bot,
    runsOn: { environmentId: runsOn.environmentId, label: runsOn.label.trim() } };
}

if (import.meta.main) {
  const [command, environmentId, label, bot] = process.argv.slice(2);
  console.log(JSON.stringify({ plugavel_frame: frameEntry(command, { environmentId, label }, bot) }, null, 2));
}
