import styles from "./Mark.module.css";

// The mark of what has a name and no picture: the first letter of the name.
// A small one goes in a line of a list.
export function Mark({
  name,
  small = false,
}: {
  name: string;
  small?: boolean;
}) {
  return (
    <span className={small ? styles.small : styles.mark} aria-hidden>
      {[...name.trim()][0]}
    </span>
  );
}
