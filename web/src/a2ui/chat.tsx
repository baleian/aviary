import {
  createComponentImplementation,
  type ReactComponentImplementation,
} from "@a2ui/react";
import { CommonSchemas } from "@a2ui/web_core/v1_0";
import { useState } from "react";
import { z } from "zod";
import { cls } from "../lib/cls.ts";
import { CodeBlock, Markdown } from "../screens/workspace/Markdown.tsx";
import { Icon } from "../ui/Icon.tsx";
import { ICONS, type IconName } from "../ui/icons.ts";
import { kids } from "./layout.tsx";
import { useStanding } from "./standing.ts";
import { type Answered, AnswerLine, Command } from "./views.tsx";

// The parts of a conversation, as components of the catalog of the console,
// which agents do not draw with: what an agent says and thinks, its plan,
// the tools that it calls and the requests that it makes of a person.

const glyph = (name: unknown, or: IconName): IconName =>
  ICONS.includes(name as IconName) ? (name as IconName) : or;

const MessageApi = {
  name: "Message",
  schema: z.object({
    text: CommonSchemas.DynamicString,
    // Whether the agent may still be writing it.
    typing: CommonSchemas.DynamicBoolean.optional(),
  }),
};

const Message = createComponentImplementation(MessageApi, ({ props }) => (
  <div className={cls("bub-a", props.typing && "typing")}>
    <Markdown text={String(props.text ?? "")} />
  </div>
));

const ThoughtApi = {
  name: "Thought",
  schema: z.object({ text: CommonSchemas.DynamicString }),
};

const Thought = createComponentImplementation(ThoughtApi, ({ props }) => (
  <details className="th">
    <summary>
      <Icon name="think" />
      Thought
      <Icon name="chev" className="chev" />
    </summary>
    <p>{props.text}</p>
  </details>
));

const PlanApi = {
  name: "Plan",
  schema: z.object({
    entries: z.array(
      z.object({
        content: z.string(),
        status: z.enum(["pending", "in_progress", "completed"]),
        priority: z.string().optional(),
      }),
    ),
    // Whether the turn has ended, and what was in progress stopped there.
    over: CommonSchemas.DynamicBoolean.optional(),
  }),
};

const Plan = createComponentImplementation(PlanApi, ({ props }) => {
  const entries = props.entries ?? [];
  const done = entries.filter((entry) => entry.status === "completed").length;
  return (
    <div className="plan">
      <div className="plan-h">
        <Icon name="list" />
        Plan
        <span className="pips">
          {entries.map((entry, index) => (
            <i
              key={index}
              className={cls(
                entry.status === "completed" && "done",
                entry.status === "in_progress" && "now",
              )}
            />
          ))}
        </span>
        <small className={cls(done === entries.length && "all")}>
          {done} of {entries.length} done
        </small>
      </div>
      <ol>
        {entries.map((entry, index) => (
          <li key={index} className={entry.status}>
            {entry.status === "completed" ? (
              <span className="c-ok">
                <Icon name="ok" className="lg" />
              </span>
            ) : entry.status === "in_progress" && !props.over ? (
              <span className="ring" />
            ) : (
              <span className="todo" />
            )}
            <span>{entry.content}</span>
            {entry.priority === "high" && (
              <span className="pri">high priority</span>
            )}
          </li>
        ))}
      </ol>
    </div>
  );
});

const StepsApi = {
  name: "Steps",
  schema: z.object({ children: CommonSchemas.ChildList }),
};

const Steps = createComponentImplementation(
  StepsApi,
  ({ props, buildChild }) => (
    <div className="steps">{kids(props.children as never, buildChild)}</div>
  ),
);

// How a request for approval was answered, as a tool call shows it.
const AnsweredSchema = z.object({
  option: z.string().optional(),
  allowed: z.boolean().optional(),
  by: z.string().optional(),
  // What the request was about, for an answer that shows without its call.
  tool: z.string().optional(),
  server: z.string().optional(),
});

const AnswerApi = { name: "Answer", schema: AnsweredSchema };

const Answer = createComponentImplementation(AnswerApi, ({ props }) => (
  <AnswerLine answer={props as Answered} alone />
));

// The icon of each kind of tool call.
const KINDS: Record<string, IconName> = {
  read: "doc",
  edit: "edit",
  delete: "trash",
  move: "arrow",
  search: "search",
  execute: "term",
  think: "think",
  fetch: "globe",
};

const ToolCallApi = {
  name: "ToolCall",
  schema: z.object({
    title: z.string(),
    kind: z.string().optional(),
    status: z.string().optional(),
    // The MCP server of a call of one of its tools.
    server: z.string().optional(),
    // Whether the turn has ended, so that a call that is not done stopped.
    over: z.boolean().optional(),
    command: z.string().optional(),
    cwd: z.string().optional(),
    exit: z.number().optional(),
    path: z.string().optional(),
    fields: z
      .array(z.object({ name: z.string(), value: z.string() }))
      .optional(),
    diff: z.string().optional(),
    output: z.string().optional(),
    // The code that a call which is not a command exited with, and what is
    // said of a call that failed without saying why.
    code: z.number().optional(),
    note: z.string().optional(),
    raw: z.string().optional(),
    answer: AnsweredSchema.optional(),
  }),
};

const ToolCall = createComponentImplementation(ToolCallApi, ({ props }) => {
  const kind = props.kind || "other";
  const failed = props.status === "failed";
  const mark =
    props.status === "completed" ? (
      <span className="c-ok">
        <Icon name="ok" className="lg" />
      </span>
    ) : failed ? (
      <span className="c-fail">
        <Icon name="fail" className="lg" />
      </span>
    ) : props.over ? (
      <span className="c-grey" title="Did not finish">
        <Icon name="cancel" className="lg" />
      </span>
    ) : props.status === "in_progress" ? (
      <span className="ring" />
    ) : (
      <span className="c-grey" title="Pending">
        <Icon name="clock" className="lg" />
      </span>
    );
  return (
    <details className="step">
      <summary>
        <span className={cls("kd", props.answer && "y")}>
          <Icon
            name={
              props.answer
                ? "shield"
                : props.server
                  ? "plug"
                  : (KINDS[kind] ?? "wrench")
            }
          />
        </span>
        <span
          className={cls(
            "step-t",
            kind === "execute" && props.title === props.command && "cmdline",
          )}
        >
          {props.title}
        </span>
        {props.server ? (
          <span className="tag srv">{props.server}</span>
        ) : (
          <span className="tag">{kind}</span>
        )}
        {mark}
        <Icon name="chev" className="chev" />
      </summary>
      <div className="step-b">
        {props.answer && <AnswerLine answer={props.answer as Answered} />}
        {props.command != null ? (
          <Command
            input={{ command: props.command, cwd: props.cwd }}
            exit={props.exit}
          />
        ) : (
          props.path && (
            <p className="step-p">
              <Icon name="doc" />
              {props.path}
            </p>
          )
        )}
        {!!props.fields?.length && (
          <dl className="step-f">
            {props.fields.map(({ name, value }) => (
              <div key={name}>
                <dt>{name}</dt>
                <dd>{value}</dd>
              </div>
            ))}
          </dl>
        )}
        {props.diff && (
          <CodeBlock text={props.diff} language="diff" bare={!!props.path} />
        )}
        {props.output && (
          <pre className={cls("code", failed && "bad")}>{props.output}</pre>
        )}
        {props.code != null && (
          <p className="step-n">
            Exited with code <b>{props.code}</b>.
          </p>
        )}
        {props.note && <p className="step-n">{props.note}</p>}
        {props.raw && (
          <details className="raw">
            <summary>
              <Icon name="chev" className="chev" />
              Raw
            </summary>
            <pre className="code">{props.raw}</pre>
          </details>
        )}
      </div>
    </details>
  );
});

// How the button of each kind of answer looks.
const STYLES: Record<string, string> = {
  allow_once: "pri",
  allow_always: "sec",
  reject_once: "dq",
  reject_always: "dq",
};

// An answer whose name is longer than this gets a line of its own.
const LONG = 26;

const RequestApi = {
  name: "Request",
  schema: z.object({
    question: z.string(),
    // A command to run, with where it runs and the paths outside the
    // workspace that it names; or else what else the call is about.
    command: z.string().optional(),
    cwd: z.string().optional(),
    outside: z.array(z.string()).optional(),
    subject: z.string().optional(),
    tag: z.string().optional(),
    server: z.string().optional(),
    diff: z.string().optional(),
    bare: z.boolean().optional(),
    input: z.string().optional(),
    options: z.array(
      z.object({
        label: CommonSchemas.DynamicString,
        kind: z.string(),
        action: CommonSchemas.Action,
      }),
    ),
    // Who is to answer, for a reader who may not.
    waiting: z.string().optional(),
    stop: CommonSchemas.Action.optional(),
  }),
};

const Request = createComponentImplementation(
  RequestApi,
  ({ props, context }) => {
    const { busy } = useStanding();
    const [chosen, setChosen] = useState("");
    const sending = busy === context.componentModel.id && chosen;
    const options = props.options ?? [];
    return (
      <div className="appr" role="group" aria-label="Request for approval">
        <div className="appr-h">
          <span className="appr-i">
            <Icon name="shield" className="lg" />
          </span>
          <div>
            <h3>{props.question}</h3>
          </div>
        </div>
        {props.command != null ? (
          <>
            <Command input={{ command: props.command }} kind={props.tag} />
            {!!props.outside?.length && (
              <p className="sub xs mono" style={{ margin: "-6px 2px 14px" }}>
                {props.outside.join(", ")}
              </p>
            )}
          </>
        ) : (
          <>
            <div className="cmd">
              <i>›</i>
              <span>{props.subject}</span>
              {props.server ? (
                <span className="tag srv">{props.server}</span>
              ) : (
                <span className="tag">{props.tag || "tool"}</span>
              )}
            </div>
            {props.diff ? (
              <CodeBlock text={props.diff} language="diff" bare={props.bare} />
            ) : (
              props.input && <pre className="code">{props.input}</pre>
            )}
          </>
        )}
        {props.waiting ? (
          <p className="appr-w">
            <Icon name="info" />
            Waiting for {props.waiting} to answer
          </p>
        ) : sending ? (
          <p className="appr-w">
            <span className="ring" />
            <b>{sending}</b>
          </p>
        ) : (
          <div
            className={cls(
              "appr-a",
              options.some((option) => String(option.label).length > LONG) &&
                "tall",
            )}
          >
            {options.map((option, index) => (
              <button
                key={index}
                className={"btn " + (STYLES[option.kind] ?? "sec")}
                type="button"
                onClick={() => {
                  setChosen(String(option.label));
                  void option.action?.();
                }}
              >
                {option.label}
              </button>
            ))}
            <span className="sp" />
            {props.stop && (
              <button
                className="btn grey"
                type="button"
                onClick={() => {
                  setChosen("");
                  void props.stop?.();
                }}
              >
                <Icon name="stop" />
                Stop turn
              </button>
            )}
          </div>
        )}
      </div>
    );
  },
);

// bold shows the parts of a text between double asterisks in bold.
function bold(text: string) {
  return text
    .split(/\*\*(.+?)\*\*/)
    .map((part, index) => (index % 2 ? <b key={index}>{part}</b> : part));
}

const LineApi = {
  name: "Line",
  schema: z.object({
    text: CommonSchemas.DynamicString,
    icon: z.string(),
    tone: z.enum(["wait", "dusk", "grey"]).optional(),
  }),
};

// Line is a line that says how something stands.
const Line = createComponentImplementation(LineApi, ({ props }) => (
  <p className="state">
    <span className={`c-${props.tone ?? "grey"}`}>
      <Icon name={glyph(props.icon, "info")} className="lg" />
    </span>
    <span>{bold(String(props.text ?? ""))}</span>
  </p>
));

const ReplyApi = {
  name: "Reply",
  schema: z.object({
    text: CommonSchemas.DynamicString,
    // Who answered, as the console shows people, if the API says.
    who: z
      .object({
        name: z.string(),
        known: z.boolean(),
        key: z.string().optional(),
        title: z.string().optional(),
      })
      .optional(),
    // Whether the answer was a button of the surface rather than words.
    pressed: z.boolean().optional(),
  }),
};

// Reply is what a person answered on a surface that the agent waited on, as
// a line of what happened on it.
const Reply = createComponentImplementation(ReplyApi, ({ props }) => (
  <p className="a2-reply">
    <Icon name={props.pressed ? "spark" : "chat"} />
    <span>
      <b>{String(props.text ?? "")}</b>
      {props.who && <> · {props.who.name}</>}
    </span>
  </p>
));

export const CHAT_PARTS: ReactComponentImplementation[] = [
  Message,
  Thought,
  Plan,
  Steps,
  ToolCall,
  Answer,
  Request,
  Line,
  Reply,
];
