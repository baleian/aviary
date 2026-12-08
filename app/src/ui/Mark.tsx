import styles from "./Mark.module.css";

// The mark of what has a name and no picture: the first letter of the name.
export function Mark({ name }: { name: string }) {
  return (
    <span className={styles.mark} aria-hidden>
      {[...name.trim()][0]}
    </span>
  );
}
