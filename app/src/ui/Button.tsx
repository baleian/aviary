import type { ComponentProps } from "react";
import styles from "./Button.module.css";

// A button with a name. The one that does what a person most likely means
// is in the primary tone, one that does what cannot be taken back in the
// tone of danger, and one that matters least is quiet.
export function Button({
  tone,
  ...props
}: ComponentProps<"button"> & { tone?: "primary" | "danger" | "quiet" }) {
  return (
    <button
      type="button"
      {...props}
      className={styles.button}
      data-tone={tone}
    />
  );
}
