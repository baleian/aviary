import { Link } from "@tanstack/react-router";
import { ChevronRight, CornerDownRight, CornerLeftUp } from "lucide-react";
import { Icon } from "../../ui/Icon.tsx";
import { Mark } from "../../ui/Mark.tsx";
import { sessionTitle } from "../overview/counts.ts";
import { type Calling, useCaller } from "./called.ts";
import styles from "./Caller.module.css";

const to = ({ session, agent }: Calling) =>
  ({
    to: "/s/$space/chat/$session",
    params: { space: agent.space, session: session.id },
  }) as const;

// In the head of the conversation: the way back to the one that called.
export function CallerMark({ caller }: { caller: Calling }) {
  const { session, agent } = caller;
  return (
    <span className={styles.crumb}>
      <Link
        {...to(caller)}
        aria-label={`Back to ${agent.name}`}
        title={`Called by ${agent.name}\n${sessionTitle(session)}`}
      >
        <Mark name={agent.name} />
      </Link>
      <Icon glyph={ChevronRight} size={13} />
    </span>
  );
}

// In a list of sessions: tells one that an agent opened.
export function CalledMark({ className }: { className?: string }) {
  return (
    <span
      role="img"
      aria-label="Called by an agent"
      title="Called by an agent"
      className={className}
    >
      <Icon glyph={CornerDownRight} size={13} />
    </span>
  );
}

// Over a message that an agent sent, from that session if it is kept.
export function CalledBy({ parent }: { parent?: string }) {
  const caller = useCaller(parent);
  if (!caller) {
    return (
      <span className={styles.by}>
        <Icon glyph={CornerLeftUp} size={14} />
        <span>Called by an agent</span>
      </span>
    );
  }
  const { session, agent } = caller;
  return (
    <Link className={styles.by} {...to(caller)}>
      <Icon glyph={CornerLeftUp} size={14} />
      <span>Called by</span>
      <Mark name={agent.name} />
      <b>{agent.name}</b>
      <span className={styles.title}>{sessionTitle(session)}</span>
    </Link>
  );
}
