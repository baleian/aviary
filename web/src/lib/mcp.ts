import type { McpServerTools, Tool, Transport } from "../api/types.ts";
import { plural, sentence, transportName } from "./format.ts";

// matches reports whether an MCP server's name, slug or one of its tools
// contains sought. It returns null for no match, and the tool's name if only
// a tool matched.
export function matches(
  server: { name: string; slug: string; tools?: { name: string }[] },
  sought: string,
): { tool?: string } | null {
  const words = sought.trim().toLowerCase();
  if (!words) return {};
  if (`${server.name} ${server.slug}`.toLowerCase().includes(words)) return {};
  const tool = server.tools?.find((each) =>
    each.name.toLowerCase().includes(words),
  );
  return tool ? { tool: tool.name } : null;
}

// said describes the result of listing a server's tools, as a test of the
// connection. transport is the transport that was used.
export function said(
  asked: McpServerTools,
  transport: Transport,
): { tone: "ok" | "bad" | ""; text: string; tools?: Tool[] } {
  if (!asked.reached) {
    return { tone: "bad", text: sentence("Not reached: " + asked.reason) };
  }
  const status = asked.status ?? 0;
  // A server that answered without listing its tools has a reason.
  if (status >= 200 && status < 300 && asked.reason) {
    return { tone: "bad", text: sentence(asked.reason) };
  }
  if (status >= 200 && status < 300) {
    const tools = asked.tools ?? [];
    return {
      tone: "ok",
      text: `Connected in ${asked.duration_ms} ms · ${plural(tools.length, "tool")}`,
      tools,
    };
  }
  if (status === 401 || status === 403) {
    return { tone: "bad", text: `The server refused the request (${status}).` };
  }
  if (status === 404 || status === 405) {
    const other = transportName(transport === "http" ? "sse" : "http");
    return {
      tone: "bad",
      text: `No MCP server answers ${transportName(transport)} at this URL (${status}). Try ${other}?`,
    };
  }
  return { tone: "bad", text: `The server answered ${status}.` };
}
