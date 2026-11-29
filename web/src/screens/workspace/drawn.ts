import type { Drawn, Part } from "../../a2ui/Surface.tsx";
import type { Item, McpServer, Turn } from "../../api/types.ts";
import { label, transportName } from "../../lib/format.ts";
import type { Who } from "../../ui/who.ts";
import {
  changed,
  exitCode,
  fieldsOf,
  findDiff,
  inputOf,
  outputText,
  outsideOf,
  pathOf,
  serverOf,
} from "./tools.ts";

// Drawing a turn: what its agent said and did, in order, as A2UI surfaces.
// The parts that the agent did not draw itself use the components of the web
// UI's catalog. Consecutive tool calls form one list of steps.

type ToolItem = Extract<Item, { type: "tool_call" }>;
type ApprovalItem = Extract<Item, { type: "approval" }>;
type SurfaceItem = Extract<Item, { type: "surface" }>;

// A block is a surface that the web UI draws, or one that the agent drew.
// waits marks a request that waits for a person's answer.
export type Block =
  | { key: string; drawn: Drawn; waits?: boolean }
  | { key: string; surface: SurfaceItem };

// Left is what people left on a turn's surfaces when they pressed their
// buttons after the turn ended: each surface's data, by surface ID, in the
// order of the turns that the presses started.
export type Left = Map<string, Record<string, unknown>[]>;

// leftOn returns what people left on each turn's surfaces, by turn ID.
export function leftOn(turns: Turn[]): Map<string, Left> {
  const left = new Map<string, Left>();
  for (const turn of [...turns].sort((a, b) => a.seq - b.seq)) {
    const acted = turn.action;
    if (!acted?.data) continue;
    const surfaces: Left = left.get(acted.turn) ?? new Map();
    left.set(acted.turn, surfaces);
    surfaces.set(acted.surface, [
      ...(surfaces.get(acted.surface) ?? []),
      acted.data,
    ]);
  }
  return left;
}

// Setting is what the parts are drawn with.
export interface Setting {
  servers: McpServer[];
  harness: string;
  // Whether the turn has ended.
  over: boolean;
  // Whether the agent may be writing the last item.
  writing: boolean;
  // Who is to answer the turn's requests, and whether the viewer may answer
  // them and stop the turn.
  asker: Who;
  answers: boolean;
  stops: boolean;
  person: (id?: string) => Who;
}

const AND = new Intl.ListFormat("en", { type: "conjunction" });
const OR = new Intl.ListFormat("en", { type: "disjunction" });

// clean drops the properties that are undefined.
function clean<T = Part>(part: Record<string, unknown>): T {
  return Object.fromEntries(
    Object.entries(part).filter(([, value]) => value !== undefined),
  ) as T;
}

const one = (
  part: Record<string, unknown>,
  data?: Record<string, unknown>,
): Drawn =>
  data
    ? { components: [clean({ ...part, id: "root" })], data }
    : { components: [clean({ ...part, id: "root" })] };

// answered returns how a request was answered: the option and by whom, or
// nothing if it was not.
function answered(
  item: ApprovalItem,
  person: (id?: string) => Who,
): { option?: string; allowed?: boolean; by?: string } {
  const option = item.options?.find((other) => other.id === item.option_id);
  if (item.outcome !== "selected" || !option) return {};
  return clean({
    option: option.name,
    allowed: option.kind.startsWith("allow"),
    by: item.answered_by ? person(item.answered_by).name : undefined,
  });
}

function tool(
  id: string,
  item: ToolItem,
  approval: ApprovalItem | undefined,
  setting: Setting,
): Part {
  const input = inputOf(item.input);
  const kind = item.kind || "other";
  // An MCP tool runs on its server, so its input says nothing about the
  // workspace.
  const mcp = !!item.mcp;
  const diff =
    findDiff(item.output) ??
    findDiff(item.input) ??
    (mcp ? null : changed(input));
  const output = outputText(item.output);
  const code = exitCode(item.output);
  const failed = item.status === "failed";
  const raw = Object.fromEntries(
    (["input", "output", "meta"] as const)
      .filter((field) => item[field] !== undefined)
      .map((field) => [field, item[field]]),
  );
  const command = !mcp && typeof input.command === "string";
  const path = mcp ? "" : pathOf(input);
  const fields = command ? [] : fieldsOf(input, mcp);
  // Leave out the exit code when the command succeeded and its output shows.
  const unsaid = code === 0 && !!output;
  return clean({
    id,
    component: "ToolCall",
    title: item.mcp?.tool ?? (item.title || kind),
    kind: item.kind,
    status: item.status,
    server: serverOf(item, setting.servers),
    over: setting.over || undefined,
    command: command ? String(input.command) : undefined,
    cwd: command && typeof input.cwd === "string" ? input.cwd : undefined,
    exit: command && !unsaid && code != null ? code : undefined,
    path: path || undefined,
    fields: fields.length
      ? fields.map(([name, value]) => ({ name, value }))
      : undefined,
    diff: diff ?? undefined,
    // With a diff, the output shows only if the call failed.
    output: output && (!diff || failed) ? output : undefined,
    code: !command && !unsaid && code != null ? code : undefined,
    note: failed && !output ? "The tool call failed." : undefined,
    raw: Object.keys(raw).length ? JSON.stringify(raw, null, 2) : undefined,
    answer: approval ? answered(approval, setting.person) : undefined,
  });
}

function request(item: ApprovalItem, setting: Setting): Drawn {
  const call = item.tool_call ?? {};
  const input = inputOf(call.input);
  const command = !call.mcp && typeof input.command === "string";
  const diff = findDiff(input) ?? (call.mcp ? null : changed(input));
  const path = call.mcp ? "" : pathOf(input);
  const outside = outsideOf(input);
  const server = call.mcp ? serverOf(call, setting.servers) : undefined;
  const question = command
    ? outside.length
      ? "May I run this command outside the workspace?"
      : "May I run this command?"
    : call.kind === "edit"
      ? "May I change this file?"
      : "May I do this?";
  return one({
    component: "Request",
    question,
    command: command ? String(input.command) : undefined,
    outside: outside.length ? outside : undefined,
    subject: command
      ? undefined
      : (call.mcp?.tool ?? (path || call.title || call.kind)),
    tag: command
      ? call.kind || "execute"
      : call.mcp
        ? undefined
        : call.kind || "tool",
    server,
    diff: command ? undefined : (diff ?? undefined),
    bare: !!path || undefined,
    input:
      !command && !diff && !path && Object.keys(input).length
        ? JSON.stringify(input, null, 2)
        : undefined,
    options: (item.options ?? []).map((option) => ({
      label: option.name,
      kind: option.kind,
      action: {
        event: {
          name: "answer",
          context: { request: item.id ?? "", option: option.id },
        },
      },
    })),
    waiting: setting.answers ? undefined : setting.asker.name,
    stop:
      setting.answers && setting.stops
        ? { event: { name: "stop" } }
        : undefined,
  });
}

function unsupported(
  item: Extract<Item, { type: "mcp_unsupported" }>,
  setting: Setting,
): Drawn | null {
  const left = item.servers ?? [];
  if (!left.length) return null;
  const names = left.map((each) => {
    const server = setting.servers.find((other) => other.id === each.id);
    return `**${server ? label(server) : each.name}**`;
  });
  const transports = [
    ...new Set(left.map((each) => transportName(each.transport))),
  ];
  return one({
    component: "Line",
    icon: "plug",
    tone: "wait",
    text: `${AND.format(names)} ${names.length === 1 ? "was" : "were"} left out: the ${setting.harness} harness does not support ${OR.format(transports)} servers.`,
  });
}

export function blocksOf(items: Item[], setting: Setting): Block[] {
  const approvals = items.filter((item) => item.type === "approval");
  const asked = (call?: string) =>
    approvals.find((item) => call && item.tool_call?.id === call);
  // A request without an outcome waits only while the turn runs: a turn can
  // end before its requests are answered, as when the harness exits.
  const waits = (request?: ApprovalItem) =>
    !!request && !request.outcome && !setting.over;
  const calls = new Map(
    items.flatMap((item) =>
      item.type === "tool_call" ? [[item.id, item]] : [],
    ),
  );
  // A harness may give a request's tool call only by its ID; the call that
  // it reported fills in the rest.
  const described = (request: ApprovalItem): ApprovalItem => {
    const call = calls.get(request.tool_call?.id);
    if (!call) return request;
    const { title, kind, input, mcp } = call;
    return {
      ...request,
      tool_call: { title, kind, input, mcp, ...request.tool_call },
    };
  };
  const out: Block[] = [];
  let steps: { key: string; parts: Part[] } | null = null;
  let thought: { block: Block; text: string } | null = null;
  const close = () => {
    if (steps) {
      const ids = steps.parts.map((part) => part.id);
      out.push({
        key: steps.key,
        drawn: {
          components: [
            { id: "root", component: "Steps", children: ids },
            ...steps.parts,
          ],
        },
      });
    }
    steps = null;
  };
  items.forEach((item, index) => {
    const key = "b" + index;
    if (item.type === "tool_call") {
      const approval = asked(item.id);
      // A tool call that waits for approval shows as its request.
      if (waits(approval)) return;
      steps ??= { key, parts: [] };
      steps.parts.push(tool("c" + index, item, approval, setting));
      return;
    }
    if (item.type === "approval") {
      if (waits(item)) {
        close();
        // Keyed by the request's ID, so that it stays the same block when
        // the turn's events arrive after its record.
        out.push({
          key: "r" + (item.id ?? index),
          drawn: request(described(item), setting),
          waits: true,
        });
      } else if (!calls.has(item.tool_call?.id)) {
        // The answer to a request shows with its tool call, if it has one.
        close();
        const call = item.tool_call;
        const answer = answered(item, setting.person);
        out.push({
          key,
          drawn: one({
            component: "Answer",
            ...answer,
            tool: answer.option ? (call?.mcp?.tool ?? call?.title) : undefined,
            server:
              answer.option && call?.mcp
                ? serverOf(call, setting.servers)
                : undefined,
          }),
        });
      }
      return;
    }
    close();
    if (item.type === "message") {
      const typing = setting.writing && index === items.length - 1;
      out.push({
        key,
        drawn: one(
          {
            component: "Message",
            text: { "@path": "/text" },
            typing: { "@path": "/typing" },
          },
          { text: item.text, typing },
        ),
      });
    } else if (item.type === "answer") {
      out.push({
        key,
        drawn: one({
          component: "Reply",
          text: item.text,
          // Without sign-in, nobody is named.
          who: item.by ? setting.person(item.by) : undefined,
          pressed: !!item.action,
        }),
      });
    } else if (item.type === "thought") {
      // Thoughts with nothing shown between them are joined into one, as
      // when only calls of show that changed earlier surfaces separate them.
      const joined =
        thought && out[out.length - 1] === thought.block ? thought : null;
      const text = joined ? joined.text + "\n\n" + item.text : item.text;
      const block = {
        key: joined ? joined.block.key : key,
        drawn: one(
          { component: "Thought", text: { "@path": "/text" } },
          { text },
        ),
      };
      if (joined) out[out.length - 1] = block;
      else out.push(block);
      thought = { block, text };
    } else if (item.type === "plan") {
      out.push({
        key,
        drawn: one({
          component: "Plan",
          entries: item.entries ?? [],
          over: setting.over,
        }),
      });
    } else if (item.type === "mcp_unsupported") {
      const drawn = unsupported(item, setting);
      if (drawn) out.push({ key, drawn });
    } else if (item.type === "surface") {
      out.push({ key: "s" + item.id, surface: item });
    }
  });
  close();
  return out;
}
