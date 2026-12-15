import { createContext, type PointerEvent, useContext } from "react";
import { type Layout, shown } from "./layout.ts";

// How the panels of a surface are arranged, with the titles that name
// them, and what arranges them as a panel moves or opens, closes a panel
// and opens it again, and drags a panel as the pointer presses its grip.
export interface Arrangement {
  layout: Layout;
  titles: Record<string, string>;
  focused?: string;
  focusPanel?: (name: string) => void;
  arrange: (layout: Layout, moved?: string) => void;
  close: (name: string) => void;
  open: (name: string) => void;
  drag: (name: string, press: PointerEvent<HTMLElement>) => void;
}

export const ArrangementContext = createContext<Arrangement | null>(null);

export function useArrangement(): Arrangement {
  const arrangement = useContext(ArrangementContext);
  if (!arrangement) throw new Error("no workspace above this component");
  return arrangement;
}

// Whether the surface shows the panel, and what closes it or opens it.
export function usePanel(name: string): [boolean, () => void] {
  const { layout, open, close, focused, focusPanel } = useArrangement();
  const showing = shown(layout).includes(name);
  return [
    showing && (!focused || focused === name),
    () => {
      if (!showing) open(name);
      else if (focusPanel) focusPanel(name);
      else close(name);
    },
  ];
}
