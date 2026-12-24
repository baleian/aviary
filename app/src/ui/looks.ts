import styles from "./Button.module.css";

export type Tone = "primary" | "danger" | "quiet";

// What makes a link look like a button.
export function looks(tone?: Tone, small = false) {
  return {
    className: styles.button,
    "data-tone": tone,
    "data-small": small || undefined,
  };
}
