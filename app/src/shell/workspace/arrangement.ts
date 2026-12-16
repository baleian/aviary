import type { LucideIcon } from "lucide-react";
import { createContext, type PointerEvent, useContext } from "react";
import { type Layout, shown } from "./layout.ts";

// How the panels of a surface are arranged, with the titles that name
// them, and what arranges them as a panel moves or opens, closes a panel
// and opens it again, and drags a panel as the pointer presses its grip.
export interface Arrangement {
  layout: Layout;
  titles: Record<string, string>;
  main: string;
  icons: Record<string, LucideIcon>;
  visible: string[];
  compact: boolean;
  maximized?: string;
  maximize: (name: string) => void;
  focusPanel: (name: string) => void;
  cycle: (name: string, step: number) => void;
  reset: () => void;
  arrange: (layout: Layout, moved: string) => void;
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
  const { layout, open, close, visible, focusPanel } = useArrangement();
  const showing = shown(layout).includes(name);
  return [
    visible.includes(name),
    () => {
      if (!showing) open(name);
      else if (!visible.includes(name)) focusPanel(name);
      else close(name);
    },
  ];
}
