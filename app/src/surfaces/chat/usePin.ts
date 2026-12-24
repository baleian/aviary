import { Pin, PinOff } from "lucide-react";
import { useSettings } from "../../shell/settings.ts";
import type { Action } from "../../ui/MoreMenu.tsx";

// What pins the session to the top of the space's list, or lets go of it,
// as a menu has it.
export function usePin(space: string, session: string): Action {
  const [{ pinned }, change] = useSettings();
  const ids = pinned[space] ?? [];
  const is = ids.includes(session);
  return {
    name: is ? "Unpin" : "Pin",
    glyph: is ? PinOff : Pin,
    key: "P",
    run: () =>
      change({
        pinned: {
          ...pinned,
          [space]: is ? ids.filter((id) => id !== session) : [...ids, session],
        },
      }),
  };
}
