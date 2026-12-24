import { Dialog } from "@base-ui/react/dialog";
import { Outlet, useRouter } from "@tanstack/react-router";
import { Menu } from "lucide-react";
import { useEffect, useState, useSyncExternalStore } from "react";
import { Icon } from "../ui/Icon.tsx";
import { Wordmark } from "../ui/Logo.tsx";
import { useSpaceEvents } from "./events.ts";
import { PlacesProvider, useVisited } from "./places.ts";
import { useSpace } from "./queries.ts";
import { useSettings } from "./settings.ts";
import { Sidebar } from "./Sidebar.tsx";
import styles from "./Window.module.css";

const narrow = matchMedia("(max-width: 760px)");
function subscribe(change: () => void) {
  narrow.addEventListener("change", change);
  return () => narrow.removeEventListener("change", change);
}

// The desktop sidebar preference stays independent of the window size.
export function Window() {
  useSpaceEvents();
  const mobile = useSyncExternalStore(subscribe, () => narrow.matches);
  return (
    <PlacesProvider value={useVisited()}>
      <div className={styles.window} data-mobile={mobile || undefined}>
        {mobile ? <MobileMenu /> : <Sidebar />}
        <main className={styles.work}>
          <Outlet />
        </main>
      </div>
    </PlacesProvider>
  );
}

function MobileMenu() {
  const [open, setOpen] = useState(false);
  const [{ air }] = useSettings();
  const router = useRouter();
  useEffect(
    () => router.subscribe("onResolved", () => setOpen(false)),
    [router],
  );
  const space = useSpace();
  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <header
        className={styles.bar}
        data-theme={air === "night" ? "dark" : undefined}
      >
        <Dialog.Trigger aria-label="Open navigation">
          <Icon glyph={Menu} size={18} />
        </Dialog.Trigger>
        <Wordmark height={21} />
        {space && <span>{space.name}</span>}
      </header>
      <Dialog.Portal>
        <Dialog.Backdrop className={styles.shade} />
        <Dialog.Popup aria-label="Navigation" className={styles.drawer}>
          <Sidebar close={() => setOpen(false)} />
        </Dialog.Popup>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
