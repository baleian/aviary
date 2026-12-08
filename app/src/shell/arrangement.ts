import { createContext, useContext } from "react";
import type { Layout } from "./layout.ts";

// How the panels of a surface are arranged, with the titles that name
// them, and what arranges them, closes a panel and opens it again.
export interface Arrangement {
  layout: Layout;
  titles: Record<string, string>;
  arrange: (layout: Layout) => void;
  close: (name: string) => void;
  open: (name: string) => void;
}

export const ArrangementContext = createContext<Arrangement | null>(null);

export function useArrangement(): Arrangement {
  const arrangement = useContext(ArrangementContext);
  if (!arrangement) throw new Error("no workspace above this component");
  return arrangement;
}

// Whether the surface shows the panel, and what closes it or opens it.
export function usePanel(name: string): [boolean, () => void] {
  const { layout, open, close } = useArrangement();
  const shown = layout.flat().includes(name);
  return [shown, () => (shown ? close(name) : open(name))];
}
