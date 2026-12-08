import { AlertDialog } from "@base-ui/react/alert-dialog";
import { type ReactNode, useState } from "react";
import { Button } from "./Button.tsx";
import styles from "./Confirm.module.css";

// Asks whether the person means what cannot be taken back: title asks,
// children say what it does, and action names the button that does it. It
// closes once that is done, and says why if it was not, after failed.
export function Confirm({
  open,
  onClose,
  title,
  action,
  failed,
  onConfirm,
  children,
}: {
  open: boolean;
  onClose: () => void;
  title: string;
  action: string;
  failed: string;
  onConfirm: () => Promise<unknown>;
  children: ReactNode;
}) {
  const [doing, setDoing] = useState(false);
  const [refused, setRefused] = useState<string>();
  const confirm = async () => {
    setDoing(true);
    setRefused(undefined);
    try {
      await onConfirm();
      onClose();
    } catch (error) {
      setRefused(error instanceof Error ? error.message : String(error));
    } finally {
      setDoing(false);
    }
  };
  return (
    <AlertDialog.Root
      open={open}
      onOpenChange={(next) => {
        if (next) return;
        setRefused(undefined);
        onClose();
      }}
    >
      <AlertDialog.Portal>
        <AlertDialog.Backdrop className={styles.backdrop} />
        <AlertDialog.Popup className={styles.dialog}>
          <AlertDialog.Title className={styles.title}>
            {title}
          </AlertDialog.Title>
          <AlertDialog.Description className={styles.says}>
            {children}
          </AlertDialog.Description>
          {refused && (
            <p className={styles.refused}>
              {failed}: {refused}
            </p>
          )}
          <div className={styles.actions}>
            <AlertDialog.Close render={<Button />}>Cancel</AlertDialog.Close>
            <Button tone="danger" disabled={doing} onClick={confirm}>
              {action}
            </Button>
          </div>
        </AlertDialog.Popup>
      </AlertDialog.Portal>
    </AlertDialog.Root>
  );
}
