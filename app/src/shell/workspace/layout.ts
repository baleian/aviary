// How the panels of a surface are arranged: a panel by its name, or parts
// side by side in a row or one under another in a column, each of them a
// panel or parts arranged the other way. The device keeps an arrangement as
// a text, with "|" between what is side by side, "," between what is one
// under another, and a row in a column in parentheses, as in
// "chat,(terminal|changes)|session".
export type Layout = string | Split;

export interface Split {
  row: boolean;
  parts: Layout[];
}

// Where a panel goes beside a part of an arrangement.
export type Side = "left" | "right" | "top" | "bottom";

// The arrangement that the text describes, of the panels that the surface
// has. The main panel is always there: at the left if the text leaves it
// out.
export function arranged(
  text: string,
  panels: readonly string[],
  main: string,
): Layout {
  const tokens = text.match(/[|,()]|[^|,()\s]+/g) ?? [];
  let at = 0;
  const placed = new Set<string>();
  // What is side by side, or one under another.
  const split = (row: boolean): Layout | undefined => {
    const parts: Layout[] = [];
    for (;;) {
      const part = row ? split(false) : one();
      if (part !== undefined) parts.push(part);
      if (tokens[at] !== (row ? "|" : ",")) break;
      at++;
    }
    return tidy({ row, parts });
  };
  // A panel, or a row in parentheses.
  const one = (): Layout | undefined => {
    const token = tokens[at];
    if (token === undefined || "|,)".includes(token)) return undefined;
    at++;
    if (token === "(") {
      const row = split(true);
      if (tokens[at] === ")") at++;
      return row;
    }
    if (!panels.includes(token) || placed.has(token)) return undefined;
    placed.add(token);
    return token;
  };
  const layout = split(true);
  if (layout === undefined) return main;
  return placed.has(main)
    ? layout
    : tidy({ row: true, parts: [main, layout] })!;
}

export function written(layout: Layout): string {
  if (typeof layout === "string") return layout;
  return layout.parts
    .map((part) =>
      typeof part !== "string" && part.row
        ? `(${written(part)})`
        : written(part),
    )
    .join(layout.row ? "|" : ",");
}

// The panels in the arrangement, from the left and from the top.
export function shown(layout: Layout): string[] {
  return typeof layout === "string" ? [layout] : layout.parts.flatMap(shown);
}

// The panel so many steps after the one, and around from the last to the
// first.
export function stepFrom(layout: Layout, name: string, step: number): string {
  const names = shown(layout);
  return names[(names.indexOf(name) + names.length + step) % names.length]!;
}

// Where the panel is in the arrangement: the part to take at each depth.
export function pathOf(layout: Layout, name: string): number[] | undefined {
  if (typeof layout === "string") return layout === name ? [] : undefined;
  for (const [at, part] of layout.parts.entries()) {
    const path = pathOf(part, name);
    if (path) return [at, ...path];
  }
  return undefined;
}

export function partAt(
  layout: Layout,
  path: readonly number[],
): Layout | undefined {
  let part: Layout | undefined = layout;
  for (const at of path) {
    part = typeof part === "string" ? undefined : part?.parts[at];
  }
  return part;
}

// The arrangement without what is empty, and without a split in another
// that runs the same way.
function tidy(layout: Layout): Layout | undefined {
  if (typeof layout === "string") return layout;
  const parts = layout.parts.flatMap((part) => {
    const tidied = tidy(part);
    if (tidied === undefined) return [];
    return typeof tidied !== "string" && tidied.row === layout.row
      ? tidied.parts
      : [tidied];
  });
  return parts.length > 1 ? { row: layout.row, parts } : parts[0];
}

function without(layout: Layout, name: string): Layout | undefined {
  if (typeof layout === "string") return layout === name ? undefined : layout;
  return tidy({
    row: layout.row,
    parts: layout.parts.flatMap((part) => without(part, name) ?? []),
  });
}

// The arrangement without the panel.
export function closed(layout: Layout, name: string): Layout {
  return without(layout, name) ?? layout;
}

// What stands where a panel goes while it is taken from where it was.
const mark = "\0";

// The arrangement with the panel beside the part at the path, on the side:
// in the split that the part is in if that runs the same way, and else in a
// new one with the part. The panel is taken from where it was.
export function placed(
  layout: Layout,
  name: string,
  at: readonly number[],
  side: Side,
): Layout {
  const row = side === "left" || side === "right";
  const put = (part: Layout, path: readonly number[]): Layout => {
    if (path.length === 0) {
      return {
        row,
        parts: side === "left" || side === "top" ? [mark, part] : [part, mark],
      };
    }
    if (typeof part === "string") return part;
    return {
      row: part.row,
      parts: part.parts.map((other, index) =>
        index === path[0] ? put(other, path.slice(1)) : other,
      ),
    };
  };
  const named = (part: Layout): Layout =>
    typeof part === "string"
      ? part === mark
        ? name
        : part
      : { row: part.row, parts: part.parts.map(named) };
  const next = without(put(layout, at), name);
  return next !== undefined && shown(next).includes(mark)
    ? named(next)
    : layout;
}

// The arrangement with the panel under another.
export function under(layout: Layout, name: string, other: string): Layout {
  const at = pathOf(layout, other);
  return at ? placed(layout, name, at, "bottom") : layout;
}

// The arrangement with the panel in a column of its own, at the right.
export function beside(layout: Layout, name: string): Layout {
  return placed(layout, name, [], "right");
}

// The arrangement with the panel in a column of its own, next after the
// part of a row that the other is in.
export function after(layout: Layout, name: string, other: string): Layout {
  const at = pathOf(layout, other) ?? [];
  while (at.length > 0 && !(partAt(layout, at.slice(0, -1)) as Split).row) {
    at.pop();
  }
  return placed(layout, name, at, "right");
}

// Where the panel is among the others, to put it there again once it has
// been closed: the side of its neighbor in its split that it is on, and the
// panels of that neighbor, as in "bottom chat" or "left session files".
// Nothing if it is alone.
export function whereIs(layout: Layout, name: string): string {
  const path = pathOf(layout, name);
  const split = path?.length ? partAt(layout, path.slice(0, -1)) : undefined;
  if (!path || typeof split !== "object") return "";
  const at = path.at(-1)!;
  const [neighbor, side]: [Layout | undefined, Side] =
    at > 0
      ? [split.parts[at - 1], split.row ? "right" : "bottom"]
      : [split.parts[1], split.row ? "left" : "top"];
  return neighbor ? [side, ...shown(neighbor)].join(" ") : "";
}

// The arrangement with the panel where whereIs said it was: beside the
// least part that has those of the panels of its neighbor that are there.
// What an older app kept is the panel that it was under. Nothing if none
// of them are there.
export function putBack(
  layout: Layout,
  name: string,
  where: string,
): Layout | undefined {
  const [first = "", ...rest] = where.split(" ").filter(Boolean);
  const sides: readonly string[] = ["left", "right", "top", "bottom"];
  const [side, names]: [Side, string[]] = sides.includes(first)
    ? [first as Side, rest]
    : ["bottom", first ? [first] : []];
  const [one, ...others] = names
    .map((other) => pathOf(layout, other))
    .filter((path) => path !== undefined);
  if (!one) return undefined;
  // The path that all of theirs begin with.
  const common: number[] = [];
  for (const [depth, part] of one.entries()) {
    if (others.some((path) => path[depth] !== part)) break;
    common.push(part);
  }
  return placed(layout, name, common, side);
}

// A box on the screen, in pixels.
export interface Box {
  left: number;
  top: number;
  width: number;
  height: number;
}

// The box around the boxes.
export function around(boxes: readonly Box[]): Box {
  const left = Math.min(...boxes.map((box) => box.left));
  const top = Math.min(...boxes.map((box) => box.top));
  return {
    left,
    top,
    width: Math.max(...boxes.map((box) => box.left + box.width)) - left,
    height: Math.max(...boxes.map((box) => box.top + box.height)) - top,
  };
}

// What a part of an arrangement is called among the sizes that the device
// keeps: its width as a part of a row, or its height as a part of a column,
// by the panels in it, as in "w:session" and "h:session+files".
export function sizeOf(part: Layout, row: boolean): string {
  return `${row ? "w" : "h"}:${shown(part).join("+")}`;
}

// What fitting an arrangement in a workspace goes by.
export interface Fitting {
  // Where each panel was in the workspace, but the one that moved.
  was: Record<string, Box>;
  // The panel that moved: how large it asks to be across a row or down a
  // column, and the panel whose room it shares, if it does.
  moved: { name: string; wants: (row: boolean) => number; shares?: string };
  // How small a part may be across a row, or down a column.
  least: (part: Layout, row: boolean) => number;
  // The panel that takes the room that the others leave.
  main: string;
  // How far apart the parts of a split are.
  gap: number;
}

// The sizes of the parts of an arrangement as it fills a workspace, in
// pixels, by what each is called among the sizes. Each part is as large as
// the panels in it were. The panel that moved takes the room that they leave,
// which is its own if it moved along its row or column. Else it takes half of
// the panel that it shares the room of, or what it asks for. The room that it
// left goes to where it went, or to the main panel. What is short is taken
// from the main panel, then from the others alike, and from the one that moved
// last. None is smaller than it may be.
export function fitted(
  layout: Layout,
  width: number,
  height: number,
  { was, moved, least, main, gap }: Fitting,
): Record<string, number> {
  const sizes: Record<string, number> = {};
  // How far the panels in the part reached, but the one that moved.
  const reached = (part: Layout, row: boolean) => {
    const boxes = shown(part)
      .filter((name) => name !== moved.name)
      .flatMap((name) => was[name] ?? []);
    if (boxes.length === 0) return undefined;
    const box = around(boxes);
    return row ? box.width : box.height;
  };
  const fit = (layout: Layout, width: number, height: number) => {
    if (typeof layout === "string") return;
    const { row, parts } = layout;
    const room = (row ? width : height) - gap * (parts.length - 1);
    const over = () => room - wanted.reduce((sum, size) => sum + size, 0);
    const smallest = parts.map((part) => least(part, row));
    const at = parts.indexOf(moved.name);
    const wanted = parts.map((part, index) =>
      index === at ? 0 : (reached(part, row) ?? smallest[index]!),
    );
    if (at >= 0) {
      const by = parts.indexOf(moved.shares ?? "");
      if (over() >= smallest[at]!) wanted[at] = over();
      else if (by < 0) wanted[at] = moved.wants(row);
      else wanted[at] = wanted[by] = (wanted[by]! - gap) / 2;
    }
    for (const [index, size] of wanted.entries()) {
      wanted[index] = Math.max(size, smallest[index]!);
    }
    const partOf = (name: string) =>
      parts.findIndex((part) => shown(part).includes(name));
    spread(wanted, smallest, over(), partOf(main), partOf(moved.name));
    for (const [index, part] of parts.entries()) {
      const size = wanted[index]!;
      sizes[sizeOf(part, row)] = Math.round(size);
      fit(part, row ? size : width, row ? height : size);
    }
  };
  fit(layout, width, height);
  return sizes;
}

// Gives the room that is over to the part with the panel that moved, or else
// to that with the main panel, or takes what is short: from that with the main
// panel first, then from the others alike by how large they are, and from that
// with the one that moved last.
function spread(
  sizes: number[],
  least: readonly number[],
  over: number,
  main: number,
  moved: number,
) {
  const all = sizes.map((_, index) => index);
  const turns =
    over > 0
      ? [moved >= 0 ? [moved] : main >= 0 ? [main] : all]
      : [
          [main],
          all.filter((index) => index !== main && index !== moved),
          [moved],
        ].filter(
          (turn) => turn.length > 0 && turn.every((index) => index >= 0),
        );
  for (const turn of turns) {
    if (Math.abs(over) < 1) return;
    over = share(sizes, least, over, turn);
  }
}

// Shares the room that is over or short among the parts by how large they
// are, none smaller than it may be. What is left is what they could not
// take.
function share(
  sizes: number[],
  least: readonly number[],
  over: number,
  parts: readonly number[],
): number {
  let open = parts.filter((index) => over > 0 || sizes[index]! > least[index]!);
  while (Math.abs(over) >= 1 && open.length > 0) {
    const total = open.reduce((sum, index) => sum + sizes[index]!, 0);
    let left = over;
    for (const index of open) {
      const was = sizes[index]!;
      const part = total > 0 ? (over * was) / total : over / open.length;
      sizes[index] = Math.max(least[index]!, was + part);
      left -= sizes[index]! - was;
    }
    over = left;
    open = open.filter((index) => over > 0 || sizes[index]! > least[index]!);
  }
  return over;
}
