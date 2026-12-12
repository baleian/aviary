// How the app shows a file over the window: as a picture, as the pages of
// a PDF, or as text.
export type View = "image" | "pdf" | "text";

// What a file is, by its name: its extension in small letters, without the
// dot, how the app shows the file if it can, and for a picture the media
// type to draw it as.
export interface Kind {
  ext: string;
  view?: View;
  type?: string;
}

// The pictures that a browser draws, by their extensions.
const pictures: Record<string, string> = {
  png: "image/png",
  jpg: "image/jpeg",
  jpeg: "image/jpeg",
  gif: "image/gif",
  webp: "image/webp",
  avif: "image/avif",
  bmp: "image/bmp",
  svg: "image/svg+xml",
  ico: "image/x-icon",
};

// The extensions of files that are text.
const texts = new Set(
  (
    "txt text log md markdown json jsonl ndjson csv tsv yaml yml toml ini conf " +
    "cfg env xml html htm css scss js mjs cjs jsx ts tsx py go rs java kt c h " +
    "cc cpp hpp cs rb php swift sh bash zsh sql diff patch tf proto graphql " +
    "gradle properties lock"
  ).split(" "),
);

// What the file is: by its name, or else by the media type that it was
// uploaded with.
export function kindOf(name: string, mediaType = ""): Kind {
  const dot = name.lastIndexOf(".");
  const ext = dot > 0 ? name.slice(dot + 1).toLowerCase() : "";
  const type = mediaType.split(";")[0]!.trim().toLowerCase();
  if (pictures[ext]) return { ext, view: "image", type: pictures[ext] };
  if (ext === "pdf") return { ext, view: "pdf" };
  if (texts.has(ext)) return { ext, view: "text" };
  if (Object.values(pictures).includes(type)) {
    return { ext, view: "image", type };
  }
  if (type === "application/pdf") return { ext, view: "pdf" };
  if (type.startsWith("text/") || type === "application/json") {
    return { ext, view: "text" };
  }
  return { ext };
}

// A name in two: its beginning, and a short end that has the extension. A
// name that is too long to show is cut at the end of its beginning, so
// that names that begin alike still tell apart: "report (2).pdf". A short
// name has no end apart.
export function split(name: string): [string, string] {
  const dot = name.lastIndexOf(".");
  const ext = dot > 0 && name.length - dot <= 9 ? name.length - dot : 0;
  const end = name.slice(-Math.min(name.length, ext + 3)).trimStart();
  return name.length - end.length < 8
    ? [name, ""]
    : [name.slice(0, -end.length), end];
}
