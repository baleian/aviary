import {
  createContext,
  type Dispatch,
  type SetStateAction,
  useCallback,
  useContext,
} from "react";

// What the panels of a session show of all that they could: the turn whose
// changes, and the work. Anything beside a panel may choose it, as the
// conversation does. Until something is chosen, the panel goes by itself.
interface Pointed {
  session: string;
  changes?: string;
  background?: string;
}

export const PointedContext = createContext<
  [Pointed | undefined, Dispatch<SetStateAction<Pointed | undefined>>] | null
>(null);

export function usePointed(session: string, panel: "changes" | "background") {
  const context = useContext(PointedContext);
  if (!context) throw new Error("no session's panels above this component");
  const [pointed, set] = context;
  const point = useCallback(
    (to?: string) =>
      set((was) => ({
        ...(was?.session === session ? was : undefined),
        session,
        [panel]: to,
      })),
    [set, session, panel],
  );
  const at = pointed?.session === session ? pointed[panel] : undefined;
  return [at, point] as const;
}
