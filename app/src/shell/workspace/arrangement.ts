import type { LucideIcon } from "lucide-react";
import {
  createContext,
  type MouseEvent,
  type PointerEvent,
  useContext,
} from "react";
import { type Layout, shown } from "./layout.ts";

// How the panels of a surface are arranged, with the titles that name
// them, and what arranges them as a panel moves or opens, closes a panel
// and opens it again, and drags a panel as the pointer presses its head.
export interface Arrangement {
  layout: Layout;
  titles: Record<string, string>;
  main: string;
  icons: Record<string, LucideIcon>;
  visible: string[];
  compact: boolean;
  narrow: boolean;
  maximized?: string;
  maximize: (name: string) => void;
  focusPanel: (name: string) => void;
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

// Whether a press is on the head itself: not on what has a use of its own,
// nor in what opens elsewhere from it, as a menu, which React tells it too.
const bare = ({ target, currentTarget }: MouseEvent) =>
  currentTarget.contains(target as Element) &&
  !(target as Element).closest("button, a, input, [role=tab]");

// What the head of a panel takes: it is dragged to move the panel, and
// pressed twice to give the panel the whole workspace, and back.
export function useHead(name?: string) {
  const arrangement = useContext(ArrangementContext);
  if (!arrangement || name === undefined) return {};
  const { layout, compact, maximized, drag, maximize } = arrangement;
  return {
    "data-moves":
      (shown(layout).length > 1 && !compact && !maximized) || undefined,
    onPointerDown: (event: PointerEvent<HTMLElement>) => {
      if (bare(event)) drag(name, event);
    },
    onDoubleClick: (event: MouseEvent) => {
      if (bare(event)) maximize(name);
    },
  };
}

// Whether the surface shows the panel, what closes it or opens it, and what
// has it show either way.
export function usePanel(name: string): [boolean, () => void, () => void] {
  const { layout, open, close, visible, focusPanel } = useArrangement();
  const showing = shown(layout).includes(name);
  const seen = visible.includes(name);
  const show = () => {
    if (!showing) open(name);
    else if (!seen) focusPanel(name);
  };
  return [seen, () => (seen ? close(name) : show()), show];
}
