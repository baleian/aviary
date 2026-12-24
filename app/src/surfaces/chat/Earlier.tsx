import { useEffect, useEffectEvent, useState } from "react";
import styles from "./Earlier.module.css";

// Reads what is before what shows, and says so if it could not be read. With
// automatic it reads on its own, and is seen only if that fails.
export function Earlier({
  what,
  onRead,
  automatic = false,
}: {
  what: string;
  onRead: () => Promise<void>;
  automatic?: boolean;
}) {
  const [reading, setReading] = useState<"busy" | "failed">();
  const begin = useEffectEvent(() => {
    onRead().catch(() => setReading("failed"));
  });
  useEffect(() => {
    if (automatic) begin();
  }, [automatic]);
  if (automatic && reading !== "failed") return null;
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
