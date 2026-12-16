import { useSuspenseQuery } from "@tanstack/react-query";
import { Link, useParams } from "@tanstack/react-router";
import {
  ArrowDownLeft,
  ArrowUpRight,
  Box,
  ChartNoAxesColumn,
  ChevronRight,
  Info,
  PanelRight,
  Plug,
} from "lucide-react";
import type { Context, Resources, Usage } from "../../../client/api.ts";
import { Panel } from "../../../shell/Panel.tsx";
import { useApi } from "../../../shell/queries.ts";
import { Section } from "../../../shell/Section.tsx";
import { Avatar } from "../../../ui/Avatar.tsx";
import { CopyButton } from "../../../ui/CopyButton.tsx";
import { Icon } from "../../../ui/Icon.tsx";
import { Mark } from "../../../ui/Mark.tsx";
import { amount, dayAndTime } from "../../../ui/when.ts";
import { agentsQuery } from "../../agents/queries.ts";
import { useContext, useReadying, useResources } from "../events.ts";
import { sessionQuery } from "../queries.ts";
import { SandboxState } from "../SandboxState.tsx";
import { Servers } from "../Servers.tsx";
import styles from "./SessionInfo.module.css";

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
  const total = usage?.total_tokens;
  return (
    <Panel name="session" title="Session" glyph={PanelRight}>
      <div className={styles.sections}>
        <div className={styles.columns}>
          <Section
            name="session:sandbox"
            title="Sandbox"
            glyph={Box}
            summary={
              <span
                className={styles.status}
                data-state={readying?.state ?? session.sandbox}
              >
                <SandboxState session={session} readying={readying} />
              </span>
            }
          >
            {agent ? (
              <Link
                className={styles.agent}
                to="/s/$space/agents/$agent"
                params={{ space, agent: agent.id }}
                title="View agent and sessions"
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
            ) : (
              <dl className={styles.facts}>
                <Identifier label="Agent ID" id={session.agent_id} />
              </dl>
            )}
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
              glyph={ChartNoAxesColumn}
              summary={
                total !== undefined && (
                  <span title={total.toLocaleString() + " tokens"}>
                    {amount(total)} tokens
                  </span>
                )
              }
            >
              {context && <WindowUsage context={context} />}
              {usage && <Tokens usage={usage} />}
            </Section>
          )}
          {(servers.length > 0 ||
            (!session.ended_at && !!agent?.mcp_servers?.length)) && (
            <Section
              name="session:servers"
              title="MCP servers"
              glyph={Plug}
              summary={servers.length + " enabled"}
            >
              <div className={styles.servers}>
                {servers.length > 0 && (
                  <ul>
                    {servers.map((server) => (
                      <li key={server.id} title={server.name}>
                        {server.name}
                      </li>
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
            glyph={Info}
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
                  <dd>
                    <Avatar name={owner.name ?? owner.subject} />
                    <span>{owner.name ?? owner.subject}</span>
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
                  {session.snapshot_until && (
                    <>
                      <dt>Snapshot until</dt>
                      <dd>{dayAndTime(session.snapshot_until)}</dd>
                    </>
                  )}
                </>
              )}
              {session.forked_from && (
                <Identifier label="Forked from" id={session.forked_from} />
              )}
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
        <CopyButton
          text={id}
          what={label === "Forked from" ? "parent session ID" : label}
        />
      </dd>
    </>
  );
}

// The context window can be smaller than the total number of tokens
// processed across the session. Only show capacity when the harness reports it.
function WindowUsage({ context: { used, size } }: { context: Context }) {
  const known = size !== undefined && size > 0;
  const percent = known ? Math.round((100 * used) / size) : undefined;
  return (
    <div className={styles.context}>
      <div className={styles.row}>
        <span>Context</span>
        <b title={used.toLocaleString() + " tokens"}>
          {amount(used)}
          {known ? " / " + amount(size) : ""}
        </b>
      </div>
      {known && (
        <>
          <Meter label="Context used" used={used} limit={size} />
          <div className={styles.remaining}>
            <span>{percent}% used</span>
            <span>{amount(Math.max(0, size - used))} left</span>
          </div>
        </>
      )}
    </div>
  );
}

function Tokens({ usage }: { usage: Usage }) {
  const { input_tokens: input, output_tokens: output } = usage;
  return (
    <>
      {(input !== undefined || output !== undefined) && (
        <div className={styles.tokens}>
          {input !== undefined && (
            <div>
              <span>
                <Icon glyph={ArrowDownLeft} size={14} />
                Tokens in
              </span>
              <b title={input.toLocaleString()}>{amount(input)}</b>
            </div>
          )}
          {output !== undefined && (
            <div>
              <span>
                <Icon glyph={ArrowUpRight} size={14} />
                Tokens out
              </span>
              <b title={output.toLocaleString()}>{amount(output)}</b>
            </div>
          )}
        </div>
      )}
      {(
        [
          ["Thought", usage.thought_tokens],
          ["Read from cache", usage.cached_read_tokens],
          ["Written to cache", usage.cached_write_tokens],
        ] as const
      ).map(
        ([label, value]) =>
          value !== undefined && (
            <div key={label} className={styles.row}>
              <span>{label}</span>
              <b title={value.toLocaleString()}>{amount(value)}</b>
            </div>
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
      <div className={styles.row}>Resources</div>
      <div className={styles.resource}>
        <span>CPU</span>
        {running ? (
          <Meter label="CPU used" used={cpu.used} limit={cpu.limit} />
        ) : (
          <div className={styles.meter} />
        )}
        <b>
          {running ? cpu.used.toFixed(2) : "—"} / {short(cpu.limit, 2)}{" "}
          {cpu.limit === 1 ? "core" : "cores"}
        </b>
      </div>
      <div className={styles.resource}>
        <span>Memory</span>
        <Meter label="Memory used" used={memory.used} limit={memory.limit} />
        <b>
          {(memory.used / size).toFixed(digits)} /{" "}
          {short(memory.limit / size, digits)} {unit}
        </b>
      </div>
    </div>
  );
}
