import { useSuspenseQuery } from "@tanstack/react-query";
import { Link, useParams } from "@tanstack/react-router";
import { ChevronRight } from "lucide-react";
import { Fragment } from "react";
import {
  type Context,
  fresh,
  type Resources,
  type Usage,
} from "../../../client/api.ts";
import { Panel } from "../../../shell/Panel.tsx";
import { useApi } from "../../../shell/queries.ts";
import { Section } from "../../../shell/Section.tsx";
import { CopyButton } from "../../../ui/CopyButton.tsx";
import { Icon } from "../../../ui/Icon.tsx";
import { Mark } from "../../../ui/Mark.tsx";
import { amount, dayAndTime } from "../../../ui/when.ts";
import { agentsQuery } from "../../agents/queries.ts";
import { useCaller } from "../called.ts";
import { useContext, useReadying, useResources } from "../events.ts";
import { sessionQuery } from "../queries.ts";
import { SandboxState } from "../SandboxState.tsx";
import { Servers } from "../Servers.tsx";
import styles from "./SessionInfo.module.css";

// What the session is and what it takes: its agent, its sandbox, its
// tokens, the MCP servers of its next turns, and whose it is.
export function SessionInfo() {
  const { space, session: id } = useParams({
    from: "/window/s/$space/chat/$session",
  });
  const api = useApi();
  const session = useSuspenseQuery(sessionQuery(api, id)).data;
  const agents = useSuspenseQuery(agentsQuery(api, space)).data;
  const agent = agents.find((other) => other.id === session.agent_id);
  const { usage, owner, last_turn: last } = session;
  const servers = session.mcp_servers ?? [];
  const context = useContext(id);
  const readying = useReadying(id);
  const resources = useResources(id);
  // Most of what a long session takes is read from the model's cache.
  const tokens = fresh(usage);
  const caller = useCaller(session.parent_session);
  return (
    <Panel name="session" title="Session">
      <div className={styles.sections}>
        {agent && (
          <Link
            className={styles.agent}
            to="/s/$space/agents/$agent"
            params={{ space, agent: agent.id }}
          >
            <Mark name={agent.name} />
            <span>
              <strong>{agent.name}</strong>
              <small>
                {agent.harness} · {agent.model}
              </small>
            </span>
            <Icon glyph={ChevronRight} size={14} />
          </Link>
        )}
        <div className={styles.columns}>
          <Section
            name="session:sandbox"
            title="Sandbox"
            summary={<SandboxState session={session} readying={readying} />}
          >
            {resources &&
              session.sandbox === "awake" &&
              !readying &&
              !session.ended_at && (
                <InUse
                  resources={resources}
                  running={last !== undefined && !last.ended_at}
                />
              )}
            {!readying && session.sandbox === "asleep" && (
              <p className={styles.note}>The next request wakes the sandbox.</p>
            )}
            {!readying &&
              !session.ended_at &&
              (!session.sandbox || session.sandbox === "lost") && (
                <p className={styles.note}>
                  The next request starts a new sandbox.
                </p>
              )}
          </Section>
          {(usage || context) && (
            <Section
              name="session:usage"
              title="Usage"
              summary={
                tokens !== undefined && (
                  <span title={tokens.toLocaleString() + " tokens"}>
                    {amount(tokens)} tokens
                  </span>
                )
              }
            >
              <dl className={styles.facts}>
                {context && <WindowUsage context={context} />}
                {usage && <Tokens usage={usage} />}
              </dl>
            </Section>
          )}
          {(servers.length > 0 ||
            (!session.ended_at && !!agent?.mcp_servers?.length)) && (
            <Section
              name="session:servers"
              title="MCP servers"
              summary={servers.length ? servers.length + " enabled" : "None"}
            >
              <div className={styles.servers}>
                {servers.length > 0 && (
                  <ul>
                    {servers.map((server) => (
                      <li key={server.id}>{server.name}</li>
                    ))}
                  </ul>
                )}
                {!session.ended_at && (
                  <Servers
                    key={id}
                    manage
                    space={space}
                    session={session}
                    agent={agent}
                  />
                )}
              </div>
            </Section>
          )}
          <Section
            name="session:details"
            title="Details"
            summary={
              last && (
                <span>
                  {last.seq} {last.seq === 1 ? "turn" : "turns"}
                </span>
              )
            }
          >
            <dl className={styles.facts}>
              {owner && (
                <>
                  <dt>Owner</dt>
                  <dd>{owner.name ?? owner.subject}</dd>
                </>
              )}
              {caller && (
                <>
                  <dt>Called by</dt>
                  <dd>
                    <Link
                      to="/s/$space/chat/$session"
                      params={{
                        space: caller.agent.space,
                        session: caller.session.id,
                      }}
                    >
                      {caller.agent.name}
                    </Link>
                  </dd>
                </>
              )}
              <dt>Started</dt>
              <dd>{dayAndTime(session.created_at)}</dd>
              {last && (
                <>
                  <dt>Last request</dt>
                  <dd>{dayAndTime(session.active_at)}</dd>
                </>
              )}
              {session.ended_at && (
                <>
                  <dt>Ended</dt>
                  <dd>{dayAndTime(session.ended_at)}</dd>
                </>
              )}
              {!agent && <Identifier label="Agent ID" id={session.agent_id} />}
              <Identifier label="Session ID" id={id} />
            </dl>
          </Section>
        </div>
      </div>
    </Panel>
  );
}

function Identifier({ label, id }: { label: string; id: string }) {
  return (
    <>
      <dt>{label}</dt>
      <dd>
        <span className={styles.id} dir="rtl" title={id}>
          <bdi dir="ltr">{id}</bdi>
        </span>
        <CopyButton text={id} what={label} />
      </dd>
    </>
  );
}

// The context window can be smaller than the total number of tokens
// processed across the session. Only show capacity when the harness reports it.
function WindowUsage({ context: { used, size } }: { context: Context }) {
  const known = size !== undefined && size > 0;
  return (
    <>
      <dt>Context</dt>
      <dd title={used.toLocaleString() + " tokens"}>
        {amount(used)}
        {known && (
          <>
            {" / " + amount(size)}
            <small>{Math.round((100 * used) / size)}%</small>
          </>
        )}
      </dd>
      {known && <Meter label="Context used" used={used} limit={size} />}
    </>
  );
}

function Tokens({ usage }: { usage: Usage }) {
  return (
    <>
      {(
        [
          ["Tokens in", usage.input_tokens],
          ["Tokens out", usage.output_tokens],
          ["Thought", usage.thought_tokens],
          ["Read from cache", usage.cached_read_tokens],
          ["Written to cache", usage.cached_write_tokens],
        ] as const
      ).map(
        ([label, value]) =>
          !!value && (
            <Fragment key={label}>
              <dt>{label}</dt>
              <dd title={value.toLocaleString()}>{amount(value)}</dd>
            </Fragment>
          ),
      )}
    </>
  );
}

function Meter({
  label,
  used,
  limit,
}: {
  label: string;
  used: number;
  limit: number;
}) {
  const fraction = limit > 0 ? Math.min(1, Math.max(0, used / limit)) : 0;
  return (
    <div
      className={styles.meter}
      role="meter"
      aria-label={label}
      aria-valuenow={Math.round(fraction * 100)}
      aria-valuemin={0}
      aria-valuemax={100}
      data-high={fraction >= 0.85 || undefined}
    >
      <span style={{ width: fraction * 100 + "%" }} />
    </div>
  );
}

const gibibyte = 1024 ** 3;

// A number with at most so many digits after the point, and no zeros at
// its end.
const short = (value: number, digits: number) =>
  String(Number(value.toFixed(digits)));

// How much of the sandbox's CPU and memory is in use, as the server told
// last: it tells while a turn runs. Between turns the CPU has no value, and
// the memory stays as the last turn left it.
function InUse({
  resources: { cpu, memory },
  running,
}: {
  resources: Resources;
  running: boolean;
}) {
  const [unit, size, digits] =
    memory.limit >= gibibyte
      ? (["GiB", gibibyte, 1] as const)
      : (["MiB", gibibyte / 1024, 0] as const);
  return (
    <div className={styles.resources} aria-label="Resources" role="group">
      <h3>Resources</h3>
      <dl className={styles.facts}>
        <dt>CPU</dt>
        <dd>
          {running ? cpu.used.toFixed(2) : "—"} / {short(cpu.limit, 2)}{" "}
          {cpu.limit === 1 ? "core" : "cores"}
        </dd>
        {running && (
          <Meter label="CPU used" used={cpu.used} limit={cpu.limit} />
        )}
        <dt>Memory</dt>
        <dd>
          {(memory.used / size).toFixed(digits)} /{" "}
          {short(memory.limit / size, digits)} {unit}
        </dd>
        <Meter label="Memory used" used={memory.used} limit={memory.limit} />
      </dl>
    </div>
  );
}
