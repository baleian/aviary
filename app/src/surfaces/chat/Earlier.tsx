import { useEffect, useEffectEvent, useState } from "react";
import styles from "./Earlier.module.css";
import { Unread } from "./files/Pictured.tsx";

// Reads what is before what shows, which begins with from, and says so if it
// could not be read. With automatic it reads on its own, and is seen only if
// that fails.
export function Earlier({
  what,
  from,
  onRead,
  automatic = false,
}: {
  what: string;
  from?: string | number;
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
  if (automatic && reading !== "failed") return <Unread />;
  return (
    <>
      <Unread key={from} read={onRead} />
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
    </>
  );
}
