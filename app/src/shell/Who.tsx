import { useMe, useSpace } from "./queries.ts";
import { roleName } from "./roles.ts";
import styles from "./Who.module.css";

// Who is signed in, and what they are in the space. Where callers do not
// sign in there is no one to name. Collapsed, it shows their initials alone.
export function Who({ collapsed = false }: { collapsed?: boolean }) {
  const me = useMe();
  const space = useSpace();
  if (me.kind === "anyone") return null;
  const name = me.name ?? me.subject ?? "";
  if (collapsed) {
    return (
      <div className={styles.who}>
        <span className={styles.avatar} role="img" aria-label={name}>
          {initials(name)}
        </span>
      </div>
    );
  }
  const role = me.admin ? "Administrator" : space?.role && roleName(space.role);
  return (
    <div className={styles.who}>
      <span className={styles.avatar} aria-hidden>
        {initials(name)}
      </span>
      <span className={styles.text}>
        <span className={styles.name}>{name}</span>
        {role && <span className={styles.role}>{role}</span>}
      </span>
    </div>
  );
}

// The first letters of the first two words of a name.
function initials(name: string): string {
  return name
    .split(/\s+/)
    .slice(0, 2)
    .map((word) => [...word][0] ?? "")
    .join("")
    .toUpperCase();
}
