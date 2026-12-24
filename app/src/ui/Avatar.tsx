import styles from "./Avatar.module.css";

// A person, by the first letters of the first two words of their name.
export function Avatar({
  name,
  large = false,
}: {
  name: string;
  large?: boolean;
}) {
  const initials = name
    .split(/\s+/)
    .slice(0, 2)
    .map((word) => [...word][0] ?? "")
    .join("")
    .toUpperCase();
  return (
    <span className={styles.avatar} data-large={large || undefined} aria-hidden>
      {initials}
    </span>
  );
}
