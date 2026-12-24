// How much of the wire a bird has that stands over its name.
const slot = 164;

export interface Perches {
  // Where the birds stand, in parts of the wire from its start, 0 to 1, and
  // how large each is, in pixels. The first have room for their names.
  birds: { at: number; size: number; named: boolean }[];
  // How many more there are than the wire has room for.
  more: number;
}

// Where birds stand on a wire of the width, in pixels: the first of those
// that need the person at its start, each over its name, and all others
// side by side to its end. The fewer there are, the larger they are.
export function perches(
  needing: number,
  others: number,
  width: number,
): Perches {
  if (width <= 0) return { birds: [], more: needing + others };
  const named = Math.min(needing, Math.floor((width * 0.55) / slot));
  const rest = needing - named + others;
  const size = width < 480 ? 40 : rest > 12 ? 46 : rest > 5 ? 54 : 62;
  const room = width - named * slot;
  const fit = Math.max(1, Math.floor(room / (size * 0.96)));
  // The last place says how many are left out.
  const shown = rest > fit ? fit - 1 : rest;
  const places = rest > fit ? fit : rest;
  const step = Math.min(size * 1.55, (room - size) / Math.max(1, places - 1));
  // A few stand together, a little before the end.
  const end = Math.min(110, (room - size - step * (places - 1)) * 0.2);
  return {
    birds: [
      ...Array.from({ length: named }, (_, nth) => ({
        at: (nth * slot + 46) / width,
        size: 62,
        named: true,
      })),
      ...Array.from({ length: shown }, (_, nth) => ({
        at: (width - end - size / 2 - (places - 1 - nth) * step) / width,
        size,
        named: false,
      })),
    ],
    more: rest - shown,
  };
}
