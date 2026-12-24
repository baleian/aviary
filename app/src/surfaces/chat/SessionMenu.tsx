import { CircleStop, Trash2 } from "lucide-react";
import type { Session } from "../../client/api.ts";
import { useMe } from "../../shell/queries.ts";
import { manages } from "../../shell/roles.ts";
import { MoreMenu } from "../../ui/MoreMenu.tsx";
import { usePin } from "./usePin.ts";

// What is done with a session in a list of them. Anyone pins it. Those who
// manage it end it, or delete its record once it has ended. A session in
// which a turn goes on is not ended from a list.
export function SessionMenu({
  space,
  session,
  onAsk,
  className,
}: {
  space: string;
  session: Session;
  onAsk: (to: "end" | "delete") => void;
  className?: string;
}) {
  const me = useMe();
  const pin = usePin(space, session.id);
  const archived = !!session.ended_at;
  const busy =
    !!session.waiting_turn_id ||
    (!!session.last_turn && !session.last_turn.ended_at);
  return (
    <MoreMenu
      label="Session menu"
      className={className}
      align="end"
      groups={[
        [pin],
        !manages(me, session) || (busy && !archived)
          ? []
          : [
              archived
                ? {
                    name: "Delete",
                    glyph: Trash2,
                    key: "⌫",
                    danger: true,
                    run: () => onAsk("delete"),
                  }
                : {
                    name: "End session",
                    glyph: CircleStop,
                    key: "E",
                    run: () => onAsk("end"),
                  },
            ],
      ]}
    />
  );
}
