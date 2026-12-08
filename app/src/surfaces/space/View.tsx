import { X } from "lucide-react";
import type { ReactNode } from "react";
import type { Agent, Header, Value } from "../../client/api.ts";
import { IconButton } from "../../ui/IconButton.tsx";
import sheet from "../../ui/sheet.module.css";
import { dayAndTime } from "../chat/when.ts";
import styles from "./Registry.module.css";
import { filledOf } from "./values.ts";

// Something that a space has registered, for those who read it and do not
// change it: its name, what closes it, and what there is to know of it,
// which ends with the agents that use it, its ID, and when it was changed
// last.
export function View({
  title,
  close,
  users,
  id,
  at,
  children,
}: {
  title: string;
  close: () => void;
  users: Agent[];
  id: string;
  at: string;
  // What it is, as the terms and descriptions of a list.
  children: ReactNode;
}) {
  return (
    <section className={`${sheet.sheet} ${styles.one}`} aria-label={title}>
      <header className={styles.head}>
        <h2>{title}</h2>
        <span className={styles.tools}>
          <IconButton label="Close" glyph={X} onClick={close} />
        </span>
      </header>
      <div className={styles.fields}>
        <dl className={styles.shown}>
          {children}
          <dt>Used by</dt>
          <dd>
            {users.length === 0
              ? "No agents"
              : users.map((agent) => agent.name).join(", ")}
          </dd>
          <dt>ID</dt>
          <dd>
            <code>{id}</code>
          </dd>
          <dt>Changed</dt>
          <dd>{dayAndTime(at)}</dd>
        </dl>
      </div>
    </section>
  );
}

// A value as it is kept: itself where it is in plain text, and otherwise
// how it is kept. auth is how the endpoint knows its callers, if not by a
// key.
export function Kept({ value, auth }: { value?: Value; auth?: string }) {
  const { kind, text } = filledOf(value, auth);
  if (kind === "plain") return <code>{text}</code>;
  if (kind === "key") {
    return (
      <>
        Store key <code>{text}</code>
      </>
    );
  }
  if (kind === "sender") return "Token of each turn's sender";
  return kind === "stored" ? "Stored secret" : "None";
}

// Names with what each has, a line each: the headers that requests carry,
// or the variables of an environment.
export function Pairs({
  pairs,
}: {
  pairs: { name: string; has: ReactNode }[];
}) {
  if (pairs.length === 0) return "None";
  return (
    <ul className={styles.pairs}>
      {pairs.map(({ name, has }) => (
        <li key={name}>
          <code>{name}</code>
          <span>{has}</span>
        </li>
      ))}
    </ul>
  );
}

// The headers that every request to an endpoint carries, each with its
// value as it is kept.
export function Carried({ headers = [] }: { headers?: Header[] }) {
  return (
    <Pairs
      pairs={headers.map((header) => ({
        name: header.name,
        has: <Kept value={header} />,
      }))}
    />
  );
}
