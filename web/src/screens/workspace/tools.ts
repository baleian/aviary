import type { McpServer, ToolCall } from "../../api/types.ts";
import { label } from "../../lib/format.ts";

// Reading tool calls. Harnesses shape their tools' input and output
// differently; these helpers try the fields that each of them uses.

// findDiff looks for a unified diff in a tool call's input or output.
export function findDiff(value: unknown, depth = 0): string | null {
  if (typeof value === "string") {
    const diff = /^(@@ |--- |\+\+\+ )/m.test(value) && /^[+-]/m.test(value);
    return diff ? value : null;
  }
  if (!value || typeof value !== "object" || depth > 3) return null;
  for (const inner of Object.values(value)) {
    const found = findDiff(inner, depth + 1);
    if (found) return found;
  }
  return null;
}

// changed returns a diff of an edit whose input gives the text before and
// after.
export function changed(input: Record<string, unknown>): string | null {
  const before = input.oldString ?? input.old_string ?? input.old_str;
  const after = input.newString ?? input.new_string ?? input.new_str;
  if (typeof before !== "string" || typeof after !== "string") return null;
  const lines = (text: string, sign: string) =>
    text ? text.split("\n").map((line) => sign + " " + line) : [];
  return ["@@", ...lines(before, "-"), ...lines(after, "+")].join("\n");
}

// outputText returns the text of a tool's output, if it has one.
export function outputText(output: unknown): string {
  if (typeof output === "string") return output;
  if (!output || typeof output !== "object") return "";
  const fields = output as Record<string, unknown>;
  for (const key of [
    "output",
    "stdout",
    "formatted_output",
    "aggregated_output",
    "content",
    "error",
    "stderr",
  ]) {
    const text = fields[key];
    if (typeof text === "string" && text) return text;
  }
  return "";
}

export function exitCode(output: unknown): number | null {
  const fields = (output ?? {}) as {
    exit_code?: unknown;
    metadata?: { exit?: unknown };
  };
  const code = fields.exit_code ?? fields.metadata?.exit;
  return typeof code === "number" ? code : null;
}

// pathOf returns the file that a tool call is about, if its input names one.
export function pathOf(input: Record<string, unknown>): string {
  const path = input.filePath || input.file_path || input.path;
  return typeof path === "string" ? path : "";
}

// inputOf returns a tool call's input as an object, or an empty one.
export function inputOf(input: unknown): Record<string, unknown> {
  return input && typeof input === "object"
    ? (input as Record<string, unknown>)
    : {};
}

// The most fields that fieldsOf returns.
const FIELDS = 6;

// Input fields shown in places of their own: the command, the file, and an
// edit's old and new text.
const SHOWN = new Set([
  "command",
  "cwd",
  "filePath",
  "file_path",
  "path",
  "oldString",
  "old_string",
  "old_str",
  "newString",
  "new_string",
  "new_str",
]);

// fieldsOf returns the plain fields of a tool call's input as text, such as a
// search's pattern. Without every, it leaves out those in SHOWN. The raw
// input has whatever it leaves out.
export function fieldsOf(
  input: Record<string, unknown>,
  every = false,
): [string, string][] {
  return Object.entries(input)
    .filter(
      ([name, value]) =>
        (every || !SHOWN.has(name)) &&
        (typeof value === "string"
          ? value !== ""
          : typeof value === "number" || typeof value === "boolean"),
    )
    .slice(0, FIELDS)
    .map(([name, value]) => [name, String(value)]);
}

// outsideOf returns the folders outside the workspace that a tool call
// reaches, if its input names them. OpenCode asks for them before asking for
// the command itself.
export function outsideOf(input: Record<string, unknown>): string[] {
  const folders = input.directories;
  if (!Array.isArray(folders)) return [];
  return folders.filter((folder) => typeof folder === "string");
}

// serverOf returns the name of a tool call's MCP server, or the call's slug
// if the project has no such server, as for the runner's own.
export function serverOf(
  call: ToolCall,
  servers: McpServer[],
): string | undefined {
  const mcp = call.mcp;
  if (!mcp) return undefined;
  const server = servers.find((each) => each.id === mcp.server);
  return server ? label(server) : mcp.slug;
}
