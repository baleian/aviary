import { useSuspenseQuery } from "@tanstack/react-query";
import { useParams } from "@tanstack/react-router";
import { Check, Copy, Plug } from "lucide-react";
import { type ReactNode, useEffect, useState } from "react";
import { useApi } from "../../shell/queries.ts";
import { Section } from "../../shell/Section.tsx";
import { PanelTools } from "../../shell/Workspace.tsx";
import { Avatar } from "../../ui/Avatar.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { IconButton } from "../../ui/IconButton.tsx";
import { Mark } from "../../ui/Mark.tsx";
import sheet from "../../ui/sheet.module.css";
import { agentsQuery } from "../agents/queries.ts";
import { useContext, useReadying } from "./events.ts";
import { sessionQuery } from "./queries.ts";
import { SandboxState } from "./SandboxState.tsx";
import styles from "./SessionInfo.module.css";
import { amount, dayAndTime } from "./when.ts";

// What there is to know of the session beside its conversation: how its
// sandbox is, what its turns used, and the facts of it. Each is a section
// that folds.
export function SessionInfo() {
  const { space, session: id } = useParams({
    from: "/window/s/$space/chat/$session",
  });
  const api = useApi();
  const session = useSuspenseQuery(sessionQuery(api, id)).data;
  const agents = useSuspenseQuery(agentsQuery(api, space)).data;
  const agent = agents.find((other) => other.id === session.agent_id);
  const { usage, owner } = session;
  // The servers that its next turns use.
  const servers = session.mcp_servers ?? [];
  const context = useContext(id);
  const sandbox = <SandboxState session={session} readying={useReadying(id)} />;
  return (
    <section className={`${sheet.sheet} ${styles.info}`} aria-label="Session">
      <header className={styles.head}>
        <h2>Session</h2>
        <PanelTools name="session" />
      </header>
      <div className={styles.sections}>
        <div className={styles.columns}>
          <Section name="session:sandbox" title="Sandbox" summary={sandbox}>
            <Row name="State">{sandbox}</Row>
          </Section>
          {(usage || context) && (
            <Section
              name="session:usage"
              title="Usage"
              summary={amount(usage?.total_tokens ?? 0)}
            >
              {context && (
                // How full the context is, as how much of the line is
                // filled.
                <Row
                  name="Context"
                  filled={
                    context.size ? context.used / context.size : undefined
                  }
                >
                  {amount(context.used)}
                  {context.size ? ` / ${amount(context.size)}` : ""}
                </Row>
              )}
              {usage && (
                <>
                  <Row name="Tokens in">{amount(usage.input_tokens ?? 0)}</Row>
                  <Row name="Tokens out">
                    {amount(usage.output_tokens ?? 0)}
                  </Row>
                  {usage.thought_tokens !== undefined && (
                    <Row name="Thought">{amount(usage.thought_tokens)}</Row>
                  )}
                  {usage.cached_read_tokens !== undefined && (
                    <Row name="Read from cache">
                      {amount(usage.cached_read_tokens)}
                    </Row>
                  )}
                  {usage.cached_write_tokens !== undefined && (
                    <Row name="Written to cache">
                      {amount(usage.cached_write_tokens)}
                    </Row>
                  )}
                </>
              )}
            </Section>
          )}
          {servers.length > 0 && (
            <Section
              name="session:servers"
              title="MCP servers"
              summary={String(servers.length)}
            >
              <ul className={styles.servers}>
                {servers.map((server) => (
                  <li key={server.id}>
                    <Icon glyph={Plug} />
                    <span>{server.name}</span>
                  </li>
                ))}
              </ul>
            </Section>
          )}
          <Section name="session:details" title="Details" summary={agent?.name}>
            <dl className={styles.facts}>
              <dt>Agent</dt>
              <dd>
                <Mark small name={agent?.name ?? "?"} />
                <span>{agent?.name}</span>
              </dd>
              {agent && (
                <>
                  <dt>Harness</dt>
                  <dd>
                    <span>
                      {agent.harness} · {agent.model}
                    </span>
                  </dd>
                </>
              )}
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
              {session.ended_at && (
                <>
                  <dt>Ended</dt>
                  <dd>{dayAndTime(session.ended_at)}</dd>
                </>
              )}
              <dt>ID</dt>
              <dd>
                <span className={styles.id}>{session.id}</span>
                <CopyButton text={session.id} />
              </dd>
            </dl>
          </Section>
        </div>
      </div>
    </section>
  );
}

// A fact of the session in a line: its name, and what it is. filled is
// how much of something the fact is, from nothing to all of it, which the
// line shows as how much of it is filled.
function Row({
  name,
  filled,
  children,
}: {
  name: string;
  filled?: number;
  children: ReactNode;
}) {
  const part = `${Math.min(Math.max(filled ?? 0, 0), 1) * 100}%`;
  return (
    <div
      className={styles.row}
      style={
        filled === undefined
          ? undefined
          : {
              background: `linear-gradient(to right, var(--fill-2) ${part}, var(--fill) ${part})`,
            }
      }
    >
      <span>{name}</span>
      <b>{children}</b>
    </div>
  );
}

// Copies the text, and says for a moment that it did.
function CopyButton({ text }: { text: string }) {
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    if (!copied) return;
    const timer = setTimeout(() => setCopied(false), 1500);
    return () => clearTimeout(timer);
  }, [copied]);
  return (
    <IconButton
      label={copied ? "Copied" : "Copy"}
      glyph={copied ? Check : Copy}
      onClick={() =>
        void navigator.clipboard.writeText(text).then(() => setCopied(true))
      }
    />
  );
}
