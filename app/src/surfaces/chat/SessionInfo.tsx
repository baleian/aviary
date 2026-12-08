import { useSuspenseQuery } from "@tanstack/react-query";
import { useParams } from "@tanstack/react-router";
import { Check, Copy } from "lucide-react";
import { type ReactNode, useEffect, useState } from "react";
import type { Session } from "../../client/api.ts";
import { useApi } from "../../shell/queries.ts";
import { Section } from "../../shell/Section.tsx";
import { PanelTools } from "../../shell/Workspace.tsx";
import { Avatar } from "../../ui/Avatar.tsx";
import { IconButton } from "../../ui/IconButton.tsx";
import { Mark } from "../../ui/Mark.tsx";
import sheet from "../../ui/sheet.module.css";
import { agentsQuery } from "../agents/queries.ts";
import { sessionQuery } from "./queries.ts";
import styles from "./SessionInfo.module.css";
import { amount, dayAndTime } from "./when.ts";

// How the sandbox of a session is, as the app names it.
const sandboxes = { awake: "Awake", asleep: "Asleep", lost: "Lost" };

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
  const sandbox = <Sandbox session={session} />;
  return (
    <section className={`${sheet.sheet} ${styles.info}`} aria-label="Session">
      <header className={styles.head}>
        <h2>Session</h2>
        <PanelTools name="session" />
      </header>
      <div className={styles.sections}>
        <Section name="session:sandbox" title="Sandbox" summary={sandbox}>
          <Row name="State">{sandbox}</Row>
        </Section>
        {usage && (
          <Section
            name="session:usage"
            title="Usage"
            summary={amount(usage.total_tokens ?? 0)}
          >
            <Row name="Tokens in">{amount(usage.input_tokens ?? 0)}</Row>
            <Row name="Tokens out">{amount(usage.output_tokens ?? 0)}</Row>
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
    </section>
  );
}

// How the session's sandbox is. A session has none before its first turn
// has one, and once it has ended.
function Sandbox({ session }: { session: Session }) {
  const state = session.sandbox;
  return (
    <>
      <i className={styles.sandbox} data-state={state ?? "none"} />
      {state ? sandboxes[state] : "None"}
    </>
  );
}

// A fact of the session in a line: its name, and what it is.
function Row({ name, children }: { name: string; children: ReactNode }) {
  return (
    <div className={styles.row}>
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
