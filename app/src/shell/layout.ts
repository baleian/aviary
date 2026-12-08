// How the panels of a surface are arranged: its columns from left to
// right, and in each its panels from top to bottom. The device keeps an
// arrangement as a text, with "|" between columns and "," between the
// panels of one, as in "chat|session".
export type Layout = string[][];

// The arrangement that the text describes, of the panels that the surface
// has. The main panel is always there: in a column of its own at the left
// if the text leaves it out.
export function arranged(
  text: string,
  panels: readonly string[],
  main: string,
): Layout {
  const placed = new Set<string>();
  const layout = text
    .split("|")
    .map((column) =>
      column.split(",").filter((name) => {
        const takes = panels.includes(name) && !placed.has(name);
        if (takes) placed.add(name);
        return takes;
      }),
    )
    .filter((column) => column.length > 0);
  return placed.has(main) ? layout : [[main], ...layout];
}

export function written(layout: Layout): string {
  return layout.map((column) => column.join(",")).join("|");
}

// The arrangement without the panel.
export function closed(layout: Layout, name: string): Layout {
  return layout
    .map((column) => column.filter((other) => other !== name))
    .filter((column) => column.length > 0);
}

// The arrangement with the panel in a column of its own, at the right.
export function beside(layout: Layout, name: string): Layout {
  return [...closed(layout, name), [name]];
}

// The arrangement with the panel in a column of its own, next after the
// column of another.
export function after(layout: Layout, name: string, other: string): Layout {
  const rest = closed(layout, name);
  const at = rest.findIndex((column) => column.includes(other));
  return rest.toSpliced(at + 1, 0, [name]);
}

// The arrangement with the panel under another.
export function under(layout: Layout, name: string, other: string): Layout {
  return closed(layout, name).map((column) =>
    column.includes(other)
      ? column.toSpliced(column.indexOf(other) + 1, 0, name)
      : column,
  );
}
