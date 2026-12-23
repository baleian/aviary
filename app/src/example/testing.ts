import { resetTurns } from "./a2a.ts";
import { beside } from "./background.ts";
import { resetEvents } from "./events.ts";
import { agents, mcpServers, providers, sequence } from "./installation.ts";
import { sessions, turns } from "./sessions.ts";
import { uploaded } from "./uploads.ts";
import { workspaces } from "./workspace.ts";

// Windows in one test share an installation. Restore it after the windows
// have closed, keeping the collections referenced by the API handlers.
const initial = structuredClone({
  agents,
  beside,
  mcpServers,
  providers,
  sequence,
  sessions,
  turns,
});

export async function resetExample() {
  await resetTurns();
  resetEvents();
  uploaded.clear();
  workspaces.clear();
  const fresh = structuredClone(initial);
  Object.assign(sequence, fresh.sequence);
  agents.splice(0, agents.length, ...fresh.agents);
  mcpServers.splice(0, mcpServers.length, ...fresh.mcpServers);
  providers.splice(0, providers.length, ...fresh.providers);
  sessions.splice(0, sessions.length, ...fresh.sessions);
  turns.clear();
  for (const [id, history] of fresh.turns) turns.set(id, history);
  beside.clear();
  for (const [id, had] of fresh.beside) beside.set(id, had);
}
