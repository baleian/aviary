import { Bird } from "./Bird.tsx";
import styles from "./Wire.module.css";

// The canary of the house on a wire, with room beside it for others: where
// there is nothing to show yet, or nothing at the address.
export function Wire({ asleep = false }: { asleep?: boolean }) {
  return (
    <span className={styles.wire} aria-hidden>
      <svg width="100%" height="24" preserveAspectRatio="none">
        <path d="M0 4Q160 22 320 4" />
      </svg>
      <Bird
        size={64}
        state={asleep ? "asleep" : "awake"}
        className={styles.canary}
      />
    </span>
  );
}
