import type { ComponentProps } from "react";
import styles from "./Button.module.css";

// A button with a name. One that does what cannot be taken back is in the
// tone of danger.
export function Button({
  tone,
  ...props
}: ComponentProps<"button"> & { tone?: "danger" }) {
  return (
    <button
      type="button"
      {...props}
      className={styles.button}
      data-tone={tone}
    />
  );
}
