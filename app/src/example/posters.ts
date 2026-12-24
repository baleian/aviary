// Posters that an agent of the example drew, as pictures in base64. They are
// too large for a list of events, as pictures are.

// A number from 0 to 1 that looks like any, and is the same each time.
const some = (seed: number) =>
  Math.abs(Math.sin(seed * 12.9898) * 43758.5453) % 1;

// The outline of hills, or of waves, from their height to the ground.
function ridge(top: number, rise: number, seed: number): string {
  const line = Array.from({ length: 65 }, (_, at) => {
    const bend = Math.sin(at / 9 + seed) + 0.5 * Math.sin(at / 4 + seed * 2.3);
    return `${at * 8} ${(top + rise * (bend + 0.12 * some(at + seed))).toFixed(1)}`;
  });
  return `M0 512L${line.join("L")}L512 512Z`;
}

interface Poster {
  sky: [string, string];
  light: { x: number; y: number; r: number; color: string };
  // From the farthest to the nearest.
  hills: string[];
  rise: number;
  flock: string;
  stars?: string;
}

function drawn({ sky, light, hills, rise, flock, stars }: Poster): string {
  const birds = Array.from({ length: 14 }, (_, at) => {
    const x = 70 + 350 * some(at + 1);
    const y = 90 + 150 * some(at + 31);
    const wing = 7 + 9 * some(at + 61);
    return `M${x.toFixed(1)} ${y.toFixed(1)}q${wing} ${-wing} ${2 * wing} 0q${wing} ${-wing} ${2 * wing} 0`;
  });
  const lights = Array.from({ length: 70 }, (_, at) => {
    const [x, y] = [512 * some(at + 7), 300 * some(at + 97)];
    return `<circle cx="${x.toFixed(1)}" cy="${y.toFixed(1)}" r="${(0.5 + 1.4 * some(at)).toFixed(1)}"/>`;
  });
  return [
    '<svg xmlns="http://www.w3.org/2000/svg" width="1024" height="1024" viewBox="0 0 512 512">',
    `<linearGradient id="s" x2="0" y2="1"><stop stop-color="${sky[0]}"/><stop offset="1" stop-color="${sky[1]}"/></linearGradient>`,
    '<rect width="512" height="512" fill="url(#s)"/>',
    `<g fill="${stars ?? sky[1]}" opacity=".7">${lights.join("")}</g>`,
    `<circle cx="${light.x}" cy="${light.y}" r="${light.r}" fill="${light.color}"/>`,
    ...hills.map(
      (color, at) =>
        `<path d="${ridge(290 + at * 48, rise, at * 1.7 + rise)}" fill="${color}"/>`,
    ),
    `<path d="${birds.join("")}" fill="none" stroke="${flock}" stroke-width="2.6" stroke-linecap="round"/>`,
    "</svg>",
  ].join("");
}

// prettier-ignore
const posters: Record<string, Poster> = {
  dawn: { sky: ["#ffb199", "#ffe8cf"], light: { x: 350, y: 250, r: 58, color: "#fff6e6" }, hills: ["#f08a7b", "#c9606f", "#8c3f63", "#4d2a4f"], rise: 22, flock: "#4d2a4f" },
  tide: { sky: ["#8fd3f4", "#e6f7fb"], light: { x: 140, y: 120, r: 46, color: "#fffbe0" }, hills: ["#59b8d9", "#3493bd", "#1f6f9c", "#154d75"], rise: 11, flock: "#154d75" },
  forest: { sky: ["#cfe8c6", "#f6f7e4"], light: { x: 380, y: 130, r: 40, color: "#ffe27a" }, hills: ["#9ac38a", "#669f63", "#3c7a4d", "#20523a"], rise: 30, flock: "#20523a" },
  night: { sky: ["#141b3c", "#3c4a86"], light: { x: 130, y: 130, r: 50, color: "#f4efcf" }, hills: ["#34427a", "#28345f", "#1b2546", "#10172e"], rise: 26, flock: "#aab6e8", stars: "#fff" },
};

// Each poster in base64, by the name of its file.
export const drawings = Object.entries(posters).map(
  ([name, poster]) => [`poster-${name}.svg`, btoa(drawn(poster))] as const,
);
