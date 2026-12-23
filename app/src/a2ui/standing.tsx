import {
  createContext,
  type CSSProperties,
  Fragment,
  type ReactNode,
  useContext,
} from "react";

// What a surface's components share: busy is the component whose action is
// being sent, locked keeps every input and button of the surface as it is,
// and version changes with each update from the agent.
export interface Standing {
  busy?: string;
  locked: boolean;
  version: number;
}

export const StandingContext = createContext<Standing>({
  locked: false,
  version: 0,
});

export function useStanding(): Standing {
  return useContext(StandingContext);
}

export type Build = (id: string, basePath?: string) => ReactNode;
export type Children =
  (string | { id: string; basePath: string })[] | undefined;

// kids draws a container's children, whether listed or made from a
// template.
export function kids(children: Children, build: Build): ReactNode[] {
  return (children ?? []).map((child, index) =>
    typeof child === "string" ? (
      <Fragment key={child}>{build(child)}</Fragment>
    ) : (
      <Fragment key={child.basePath || index}>
        {build(child.id, child.basePath)}
      </Fragment>
    ),
  );
}

// grow returns the style of a component with a weight in its row or column.
export function grow(weight?: number | null): CSSProperties | undefined {
  return weight ? { flex: `${weight} 1 0`, minWidth: 0 } : undefined;
}
