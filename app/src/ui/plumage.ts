import { createContext, useContext } from "react";

// The plumage of an agent: the bird that it is drawn as, and the colors that
// tell it apart where there is no room for one.

type Pattern =
  "dots" | "lines" | "bars" | "bar" | "scales" | "stripes" | "tip" | "shoulder";
type Beak = "cone" | "thin" | "long" | "curved" | "hook" | "puffin" | "toucan";

export interface Species {
  body: string;
  breast: string;
  // The wing, and what is drawn on it.
  wing: string;
  mark: string;
  pattern: Pattern;
  beak: Beak;
  beakOf: string;
  // What some have on the head, around the neck or under the breast.
  cap?: string;
  cheek?: string;
  face?: string;
  throat?: string;
  mask?: string;
  collar?: string;
  belly?: string;
  specks?: string;
  crest?: "tall" | "swept" | "fan";
  tail?: "long";
  // An eye on a dark head has a ring.
  ring?: boolean;
  // The two colors of its mark, and the ground that it stands before in a
  // light theme and in a dark one.
  tones: [string, string];
  ground: [string, string];
}

// prettier-ignore
const birds: Record<string, Species> = {
  kingfisher: { body: "#1d7f90", breast: "#e9853c", cap: "#13606f", cheek: "#f6f0e2", wing: "#125868", mark: "#86d6df", pattern: "dots", beak: "long", beakOf: "#22323b", tones: ["#1d7f90", "#e9853c"], ground: ["#d9eeee", "#12333b"] },
  cardinal: { body: "#c93a3c", breast: "#df5149", mask: "#2c1b20", wing: "#9c2a33", mark: "#c93a3c", pattern: "lines", crest: "tall", beak: "cone", beakOf: "#f1903f", tones: ["#c93a3c", "#8d2530"], ground: ["#fbe1da", "#3f1b1f"] },
  jay: { body: "#3f72c6", breast: "#f0f2f5", cap: "#2d57a1", collar: "#1f2c44", wing: "#2d57a1", mark: "#dfe9f8", pattern: "bars", crest: "swept", beak: "cone", beakOf: "#1f2c44", tones: ["#2d57a1", "#86abe8"], ground: ["#dde7f7", "#182844"] },
  siskin: { body: "#96a53a", breast: "#d8d46c", cap: "#2d3527", wing: "#3c4632", mark: "#e3dc7c", pattern: "bars", beak: "thin", beakOf: "#5d6650", tones: ["#4a5a34", "#a9b545"], ground: ["#eff1d5", "#2b3018"] },
  robin: { body: "#7d6b56", breast: "#e4693b", face: "#e4693b", belly: "#f3ebde", wing: "#65553f", mark: "#8f7c65", pattern: "lines", beak: "thin", beakOf: "#3a322a", tones: ["#7d6b56", "#e4693b"], ground: ["#f4e7da", "#35291e"] },
  bullfinch: { body: "#7d8997", breast: "#e78c86", cap: "#24272f", wing: "#2b2f39", mark: "#e9ecef", pattern: "bar", beak: "cone", beakOf: "#24272f", tones: ["#5c6878", "#e78c86"], ground: ["#f9e5e2", "#39231f"] },
  magpie: { body: "#262c3e", breast: "#f5f6f7", wing: "#1f6f7d", mark: "#f5f6f7", pattern: "shoulder", tail: "long", beak: "cone", beakOf: "#1b1e2a", ring: true, tones: ["#262c3e", "#2b8c9c"], ground: ["#dfe9ec", "#1f2c34"] },
  galah: { body: "#e6909f", breast: "#df7488", cap: "#f6ced5", wing: "#98a1ad", mark: "#b6bec8", pattern: "scales", crest: "swept", beak: "hook", beakOf: "#efe8dc", tones: ["#e27f91", "#98a1ad"], ground: ["#fce6ea", "#3d212b"] },
  beeeater: { body: "#2c9d90", breast: "#38b3a1", cap: "#9c4d2b", throat: "#eec964", mask: "#1e2a2c", wing: "#9c4d2b", mark: "#3f9561", pattern: "tip", beak: "curved", beakOf: "#1e2a2c", tones: ["#a8542f", "#2fae9c"], ground: ["#dcf1ec", "#143633"] },
  lovebird: { body: "#52a04d", breast: "#6cb35f", throat: "#f18b5d", face: "#f18b5d", wing: "#3b813e", mark: "#6cb35f", pattern: "scales", beak: "hook", beakOf: "#d9483b", tones: ["#f18b5d", "#4a9a47"], ground: ["#e3f0da", "#1f351e"] },
  hoopoe: { body: "#db9d6f", breast: "#e6b48d", wing: "#2e2a2c", mark: "#f4eee6", pattern: "stripes", crest: "fan", beak: "curved", beakOf: "#4a3b33", tones: ["#db9d6f", "#3a3436"], ground: ["#f9e8d9", "#38281d"] },
  starling: { body: "#403a6b", breast: "#544c8d", wing: "#2f6f6c", mark: "#c3bdee", pattern: "dots", specks: "#c3bdee", beak: "thin", beakOf: "#e2c552", ring: true, tones: ["#4a437d", "#3a8a84"], ground: ["#e6e3f5", "#26223f"] },
  tanager: { body: "#e55b31", breast: "#ee7343", wing: "#2b2831", mark: "#4a4552", pattern: "lines", beak: "cone", beakOf: "#e3dccd", tones: ["#e55b31", "#2b2831"], ground: ["#fde3d8", "#411f15"] },
  bluetit: { body: "#7ea55f", breast: "#ecd663", cap: "#3f78ca", cheek: "#ffffff", mask: "#22304a", wing: "#4b86c7", mark: "#e8f0fa", pattern: "bar", beak: "thin", beakOf: "#22304a", tones: ["#4b86c7", "#8bb061"], ground: ["#e1edf7", "#1a2c3f"] },
  puffin: { body: "#272c36", breast: "#f5f6f6", face: "#edf0f1", cap: "#272c36", wing: "#363d49", mark: "#4c5563", pattern: "lines", beak: "puffin", beakOf: "#ea6a2e", ring: true, tones: ["#272c36", "#ea6a2e"], ground: ["#dfecf0", "#1f2f36"] },
  toucan: { body: "#25282f", breast: "#25282f", throat: "#f7ecbe", face: "#f7ecbe", wing: "#363b45", mark: "#4a505c", pattern: "lines", beak: "toucan", beakOf: "#f1932f", ring: true, tones: ["#f1932f", "#3a3f4a"], ground: ["#dff0e4", "#1b3225"] },
  nuthatch: { body: "#5f82a7", breast: "#ecbd8f", mask: "#25303c", throat: "#f8efe4", wing: "#496a8d", mark: "#7f9fbf", pattern: "lines", beak: "thin", beakOf: "#25303c", tones: ["#5f82a7", "#e2ad7b"], ground: ["#e2ebf4", "#1d2c3b"] },
  waxwing: { body: "#b3927e", breast: "#d3b7a3", mask: "#2a211e", wing: "#75666a", mark: "#d5564a", pattern: "tip", crest: "swept", beak: "cone", beakOf: "#2a211e", tones: ["#b08d78", "#d5564a"], ground: ["#f4e9e1", "#362a22"] },
  rosefinch: { body: "#c8486e", breast: "#e5819d", wing: "#7a3b51", mark: "#d57d96", pattern: "bars", beak: "cone", beakOf: "#8c6d6d", tones: ["#d25579", "#7a3b51"], ground: ["#fbe1ea", "#401c2c"] },
  oriole: { body: "#f09a30", breast: "#f3ab49", cap: "#27242c", throat: "#27242c", wing: "#27242c", mark: "#f5efe6", pattern: "bar", beak: "cone", beakOf: "#6a7682", ring: true, tones: ["#27242c", "#f09a30"], ground: ["#fdebd2", "#3f2c13"] },
  dove: { body: "#a7b3c1", breast: "#d9c5cc", collar: "#2f3a46", wing: "#8a98a8", mark: "#5c6a7a", pattern: "bars", beak: "thin", beakOf: "#59636f", tones: ["#8a98a8", "#cfa9b6"], ground: ["#e9edf3", "#262e37"] },
  violetear: { body: "#6646ad", breast: "#2fa78c", wing: "#4a3187", mark: "#8a6bd0", pattern: "lines", beak: "long", beakOf: "#2b2440", ring: true, tones: ["#6b4bb4", "#2fa78c"], ground: ["#e9e3f9", "#2a1e47"] },
  roller: { body: "#3da8ca", breast: "#62bfd9", cap: "#2f95b6", wing: "#b97b41", mark: "#1f5f8a", pattern: "tip", beak: "cone", beakOf: "#2b2f33", tones: ["#3da8ca", "#b97b41"], ground: ["#dbf0f7", "#123441"] },
  zebrafinch: { body: "#9aa0a8", breast: "#f0efec", cheek: "#dd8a45", collar: "#33363c", wing: "#7d848d", mark: "#aeb4bb", pattern: "lines", beak: "cone", beakOf: "#e55a32", tones: ["#878e97", "#e55a32"], ground: ["#eef0ee", "#2b2f31"] },
};

// The bird of the house. No agent is one: it is where there is no agent, and
// in the app's own name.
const canary: Species = {
  body: "#ffc53d",
  breast: "#ffd67a",
  wing: "#e09c17",
  mark: "#ffc53d",
  pattern: "lines",
  beak: "cone",
  beakOf: "#e8762d",
  tones: ["#ffc53d", "#e09c17"],
  ground: ["#fff3d3", "#3d300f"],
};

// What an agent is drawn as: a bird, in its own colors or with their hues
// turned by some steps. look names both, as "robin" or "robin/2", which is
// what the server keeps of it.
export interface Plumage {
  look: string;
  bird: string;
  species: Species;
  turned: number;
}

// The birds, by their names.
export const species = Object.keys(birds);

const names: Record<string, string> = {
  beeeater: "Bee-eater",
  bluetit: "Blue tit",
  zebrafinch: "Zebra finch",
};

// What people call the bird.
export const called = (bird: string) =>
  names[bird] ?? bird.charAt(0).toUpperCase() + bird.slice(1);

// How many colors a bird is offered in.
export const colors = 5;

const plumage = (bird: string, turned: number): Plumage => ({
  look: turned > 0 ? `${bird}/${turned}` : bird,
  bird,
  species: birds[bird]!,
  turned,
});

// The plumage of a look, if it names one.
export function plumageOf(look = ""): Plumage | undefined {
  const [, bird = "", turned = "0"] =
    /^([a-z]+)(?:\/(\d\d?))?$/.exec(look) ?? [];
  return Object.hasOwn(birds, bird) ? plumage(bird, Number(turned)) : undefined;
}

function hash(name: string): number {
  let sum = 7;
  for (const letter of name)
    sum = (Math.imul(sum, 31) + letter.codePointAt(0)!) >>> 0;
  // Names that differ in their last letter alone are not neighbors.
  sum = Math.imul(sum ^ (sum >>> 15), 0x2c1b3c6d) >>> 0;
  return (sum ^ (sum >>> 13)) >>> 0;
}

// The plumage that the name gives to an agent: the first that none of the
// looks is, from where the name leads. Once every bird is taken, it is one
// in turned hues.
export function plumageFor(name: string, looks: ReadonlySet<string>): Plumage {
  const first = hash(name);
  for (let turned = 0; ; turned++)
    for (let step = 0; step < species.length; step++) {
      const bird = species[(first + step) % species.length]!;
      const free = plumage(bird, turned);
      if (!looks.has(free.look)) return free;
    }
}

// The plumage of each agent of a space, by its name. It is the one that was
// picked for the agent. One without has the one that its name gives it, as
// if every agent registered before had its own that way: so it keeps that as
// others come, or have another picked.
export function plumages(
  agents: readonly { name: string; created_at: string; look?: string }[],
): Map<string, Plumage> {
  const worn = new Map<string, Plumage>();
  const given = new Set<string>();
  for (const { name, look } of agents.toSorted((a, b) =>
    a.created_at < b.created_at ? -1 : a.created_at > b.created_at ? 1 : 0,
  )) {
    if (worn.has(name)) continue;
    const own = plumageFor(name, given);
    given.add(own.look);
    worn.set(name, plumageOf(look) ?? own);
  }
  return worn;
}

export const PlumageContext = createContext<ReadonlyMap<string, Plumage>>(
  new Map(),
);

// The plumage of the look, or else of the agent of the name, which is the
// name's own for one that is not of the open space. Without either it is the
// canary's.
export function usePlumage(name?: string, look?: string): Plumage {
  const worn = useContext(PlumageContext);
  const picked = plumageOf(look);
  if (picked) return picked;
  if (name === undefined)
    return { look: "", bird: "canary", species: canary, turned: 0 };
  return worn.get(name) ?? plumageFor(name, new Set());
}

// The color in turned hues: as light as it was, and no more vivid than
// feathers are, which some hues would be at the chroma of others.
const turn = (hex: string, turned: number) =>
  turned > 0
    ? `oklch(from ${hex} l min(c, 0.11) calc(h + ${turned * 74}))`
    : hex;

// The ground that the bird of the agent stands before.
export function groundOf({ species, turned }: Plumage): string {
  const [light, dark] = species.ground.map((hex) => turn(hex, turned));
  return `light-dark(${light}, ${dark})`;
}

// A color of the plumage in both themes, in turned hues. One that is nearly
// black is lifted in the dark, where it would not be seen.
export function shown(hex: string, turned: number): string {
  const color = turn(hex, turned);
  const [red = 0, green = 0, blue = 0] = [1, 3, 5].map(
    (at) => (parseInt(hex.slice(at, at + 2), 16) / 255) ** 2.2,
  );
  const light = 0.2126 * red + 0.7152 * green + 0.0722 * blue;
  if (light >= dim) return color;
  const by = Math.round(12 + 42 * (1 - light / dim));
  return `light-dark(${color}, color-mix(in srgb, ${color}, ${slate} ${by}%))`;
}

const dim = 0.075;
const slate = "#9fb0c8";
