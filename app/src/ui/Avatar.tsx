import styles from "./Avatar.module.css";

// A person, by the first letters of the first two words of their name.
export function Avatar({ name }: { name: string }) {
  const initials = name
    .split(/\s+/)
    .slice(0, 2)
    .map((word) => [...word][0] ?? "")
    .join("")
    .toUpperCase();
  return (
    <span className={styles.avatar} aria-hidden>
      {initials}
    </span>
  );
}
