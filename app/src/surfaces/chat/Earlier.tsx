import { useState } from "react";
import styles from "./Earlier.module.css";

// Reads what is before what shows, and says so if it could not be read.
export function Earlier({
  what,
  onRead,
}: {
  what: string;
  onRead: () => Promise<void>;
}) {
  const [reading, setReading] = useState<"busy" | "failed">();
  return (
    <button
      type="button"
      className={styles.earlier}
      disabled={reading === "busy"}
      onClick={() => {
        setReading("busy");
        onRead().then(
          () => setReading(undefined),
          () => setReading("failed"),
        );
      }}
    >
      {reading === "failed"
        ? `Could not load earlier ${what} · Retry`
        : `Earlier ${what}`}
    </button>
  );
}
