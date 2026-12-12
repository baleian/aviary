import {
  around,
  type Box,
  type Layout,
  pathOf,
  placed,
  shown,
  type Side,
  written,
} from "./layout.ts";

// Where a panel that is dragged goes: beside the part of the arrangement at
// the path, on the side. One that is dropped on a panel shares its room.
export interface Target {
  at: number[];
  side: Side;
  shares?: string;
}

// Where a panel would go, and what shows it: the half of the panel that it
// would share, or a line where it would open between parts and push them
// aside.
export interface Found {
  target: Target;
  box: Box;
  line: boolean;
}

// How far into the panels an edge of the workspace takes what is dropped,
// how far out of them, past the edge, and how far on each side of a gap
// between parts, in pixels.
const edge = 16;
const margin = 8;
const reach = 12;

// How thick the line is that shows where a part would open.
const thick = 4;

// Where the panel goes if it is dropped at the point, by the boxes that the
// panels of the arrangement are in. At an edge of the workspace it goes
// beside all the others, in a gap between parts it goes between them, and
// on a panel it goes beside that one, at the side that the point is
// nearest. It goes nowhere if it would stay as it is.
export function targetAt(
  layout: Layout,
  boxes: Record<string, Box>,
  name: string,
  x: number,
  y: number,
): Found | undefined {
  const found = (target: Target, box: Box, line: boolean) =>
    written(placed(layout, name, target.at, target.side)) === written(layout)
      ? undefined
      : { target, box, line };
  const all = around(shown(layout).flatMap((panel) => boxes[panel] ?? []));
  const right = all.left + all.width;
  const bottom = all.top + all.height;
  if (
    x < all.left - margin ||
    x > right + margin ||
    y < all.top - margin ||
    y > bottom + margin
  ) {
    return undefined;
  }

  const [side, distance] = nearest([
    ["left", x - all.left],
    ["right", right - x],
    ["top", y - all.top],
    ["bottom", bottom - y],
  ]);
  if (distance < edge) {
    // A line in the margin past the edge.
    const outside = margin / 2 + thick / 2;
    const box =
      side === "left" || side === "right"
        ? {
            left:
              side === "left" ? all.left - outside : right + outside - thick,
            top: all.top,
            width: thick,
            height: all.height,
          }
        : {
            left: all.left,
            top: side === "top" ? all.top - outside : bottom + outside - thick,
            width: all.width,
            height: thick,
          };
    return found({ at: [], side }, box, true);
  }

  const gap = gapsOf(layout, boxes)
    .map((gap) => ({ ...gap, distance: gap.row ? x - gap.at : y - gap.at }))
    .filter(
      ({ row, distance, box }) =>
        Math.abs(distance) <= (row ? box.width : box.height) / 2 + reach &&
        (row
          ? y >= box.top && y <= box.top + box.height
          : x >= box.left && x <= box.left + box.width),
    )
    .sort((one, other) => Math.abs(one.distance) - Math.abs(other.distance))
    .at(0);
  if (gap) {
    const box = gap.row
      ? { ...gap.box, left: gap.at - thick / 2, width: thick }
      : { ...gap.box, top: gap.at - thick / 2, height: thick };
    return found(
      { at: gap.after, side: gap.row ? "right" : "bottom" },
      box,
      true,
    );
  }

  const over = shown(layout).find((panel) => {
    const box = boxes[panel];
    return (
      box &&
      x >= box.left &&
      x <= box.left + box.width &&
      y >= box.top &&
      y <= box.top + box.height
    );
  });
  if (over === undefined || over === name) return undefined;
  const box = boxes[over]!;
  const across = (x - box.left) / box.width;
  const down = (y - box.top) / box.height;
  const [on] = nearest([
    ["left", across],
    ["right", 1 - across],
    ["top", down],
    ["bottom", 1 - down],
  ]);
  const half =
    on === "left" || on === "right"
      ? {
          ...box,
          left: on === "left" ? box.left : box.left + box.width / 2,
          width: box.width / 2,
        }
      : {
          ...box,
          top: on === "top" ? box.top : box.top + box.height / 2,
          height: box.height / 2,
        };
  return found(
    { at: pathOf(layout, over)!, side: on, shares: over },
    half,
    false,
  );
}

function nearest(sides: [Side, number][]): [Side, number] {
  return sides.reduce((one, other) => (other[1] < one[1] ? other : one));
}

// A gap between two parts of a split: the path of the part before it,
// whether the split is a row, the line down its middle (across a row, or
// down a column), and its box.
interface Gap {
  after: number[];
  row: boolean;
  at: number;
  box: Box;
}

function gapsOf(layout: Layout, boxes: Record<string, Box>): Gap[] {
  const gaps: Gap[] = [];
  const walk = (part: Layout, path: number[]) => {
    if (typeof part === "string") return;
    const spans = part.parts.map((one) =>
      around(shown(one).flatMap((panel) => boxes[panel] ?? [])),
    );
    const whole = around(spans);
    for (const [index, one] of part.parts.entries()) {
      walk(one, [...path, index]);
      const before = spans[index]!;
      const next = spans[index + 1];
      if (!next) continue;
      const box = part.row
        ? {
            left: before.left + before.width,
            top: whole.top,
            width: next.left - before.left - before.width,
            height: whole.height,
          }
        : {
            left: whole.left,
            top: before.top + before.height,
            width: whole.width,
            height: next.top - before.top - before.height,
          };
      gaps.push({
        after: [...path, index],
        row: part.row,
        at: part.row ? box.left + box.width / 2 : box.top + box.height / 2,
        box,
      });
    }
  };
  walk(layout, []);
  return gaps;
}
