import { type CSSProperties, Fragment, type ReactNode } from "react";

// What the containers of a surface share.

export type Build = (id: string, basePath?: string) => ReactNode;
export type Children =
  (string | { id: string; basePath: string })[] | undefined;

// kids renders the children of a container, whether they are listed or
// made from a template.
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

// grow is the style of a component that has a weight in its row or column.
export function grow(weight?: number): CSSProperties | undefined {
  return weight ? { flex: `${weight} 1 0`, minWidth: 0 } : undefined;
}
