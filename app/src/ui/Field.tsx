import type { ComponentProps, CSSProperties, ReactNode } from "react";
import styles from "./Field.module.css";

// A field of a form: its name over what the person fills in, and under
// that what is wrong with it, or else a note on it. One that holds several
// controls is a group by its name, and each control names itself.
export function Field({
  name,
  note,
  wrong,
  group = false,
  children,
}: {
  name: string;
  note?: ReactNode;
  wrong?: string;
  group?: boolean;
  children: ReactNode;
}) {
  const under = wrong ? (
    <span className={styles.wrong} role="alert">
      {wrong}
    </span>
  ) : (
    note && <span className={styles.note}>{note}</span>
  );
  return group ? (
    <div className={styles.field} role="group" aria-label={name}>
      <span className={styles.name}>{name}</span>
      {children}
      {under}
    </div>
  ) : (
    // What is under the field is no part of its name.
    <div className={styles.field}>
      <label className={styles.field}>
        <span className={styles.name}>{name}</span>
        {children}
      </label>
      {under}
    </div>
  );
}

// A line of text that the person writes.
export function TextInput(props: Omit<ComponentProps<"input">, "className">) {
  return (
    <input
      type="text"
      autoComplete="off"
      spellCheck={false}
      {...props}
      className={styles.input}
    />
  );
}

// Lines of text that the person writes, as tall as they are: at least as
// rows of them.
export function TextArea({
  rows = 3,
  ...props
}: Omit<ComponentProps<"textarea">, "className" | "style">) {
  return (
    <textarea
      rows={rows}
      autoComplete="off"
      spellCheck={false}
      {...props}
      className={`${styles.input} ${styles.area}`}
      style={{ "--rows": rows } as CSSProperties}
    />
  );
}
