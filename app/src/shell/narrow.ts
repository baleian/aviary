import { useSyncExternalStore } from "react";

const query = matchMedia("(max-width: 760px)");
function subscribe(changed: () => void) {
  query.addEventListener("change", changed);
  return () => query.removeEventListener("change", changed);
}

// Whether the window has room for one sheet alone, as on a phone.
export const useNarrow = () =>
  useSyncExternalStore(subscribe, () => query.matches);
