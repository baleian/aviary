import { useState } from "react";
import type { Session } from "../../client/api.ts";
import { Ending } from "./Ending.tsx";

// Asks about one session of a list, which the question names, before it is
// ended or deleted. What was asked stays as the question closes.
export function useEnding(space: string) {
  const [asked, setAsked] = useState<{
    session: Session;
    to: "end" | "delete";
  }>();
  const [open, setOpen] = useState(false);
  return {
    ask(session: Session, to: "end" | "delete") {
      setAsked({ session, to });
      setOpen(true);
    },
    question: (
      <Ending
        space={space}
        session={asked?.session}
        to={asked?.to ?? "end"}
        named
        open={open}
        onClose={() => setOpen(false)}
      />
    ),
  };
}
