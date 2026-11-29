// How the web UI previews a file.
export type View = "image" | "pdf" | "text";

// Family sets the color of a file's tile.
export type Family =
  | "image"
  | "pdf"
  | "sheet"
  | "slides"
  | "doc"
  | "media"
  | "archive"
  | "text"
  | "other";

export interface Kind {
  // The lowercase extension without the dot, or "" if there is none.
  ext: string;
  family: Family;
  // Unset if the web UI cannot preview the file.
  view?: View;
  // The media type to render an image as.
  type?: string;
}

// Image formats that browsers render, by extension.
const PICTURES: Record<string, string> = {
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

const FAMILIES: [Family, string][] = [
  ["image", "heic heif tif tiff psd raw"],
  ["pdf", "pdf"],
  ["sheet", "xlsx xls xlsm ods numbers csv tsv"],
  ["slides", "pptx ppt odp key"],
  ["doc", "docx doc odt rtf pages hwp hwpx"],
  ["media", "mp3 wav m4a ogg flac aac mp4 mov webm mkv avi"],
  ["archive", "zip tar gz tgz bz2 xz zst 7z rar"],
];

const TEXTS = new Set(
  (
    "txt text log md markdown json jsonl ndjson csv tsv yaml yml toml ini conf " +
    "cfg env xml html htm css scss js mjs cjs jsx ts tsx py go rs java kt c h " +
    "cc cpp hpp cs rb php swift sh bash zsh sql diff patch tf proto graphql " +
    "gradle properties lock"
  ).split(" "),
);

const BY_EXT = new Map<string, Family>(
  FAMILIES.flatMap(([family, exts]) =>
    exts.split(" ").map((ext): [string, Family] => [ext, family]),
  ),
);

// split divides a name into a head and a short tail that holds the
// extension, so that a name too long to fit is truncated at the end of the
// head. A short name has an empty tail.
export function split(name: string): [string, string] {
  const dot = name.lastIndexOf(".");
  const ext = dot > 0 && name.length - dot <= 9 ? name.length - dot : 0;
  // The end of the stem tells apart names that begin alike: "… (2).png".
  const kept = name.slice(-Math.min(name.length, ext + 3)).trimStart();
  return name.length - kept.length < 8
    ? [name, ""]
    : [name.slice(0, -kept.length), kept];
}

// kindOf classifies a file by its name, or else by the media type that its
// uploader gave.
export function kindOf(name: string, mediaType = ""): Kind {
  const dot = name.lastIndexOf(".");
  const ext = dot > 0 ? name.slice(dot + 1).toLowerCase() : "";
  const type = mediaType.split(";")[0].trim().toLowerCase();
  if (PICTURES[ext]) {
    return { ext, family: "image", view: "image", type: PICTURES[ext] };
  }
  if (ext === "pdf") return { ext, family: "pdf", view: "pdf" };
  const family = BY_EXT.get(ext);
  if (TEXTS.has(ext)) return { ext, family: family ?? "text", view: "text" };
  if (family) return { ext, family };
  // An unknown extension: go by the media type.
  if (Object.values(PICTURES).includes(type)) {
    return { ext, family: "image", view: "image", type };
  }
  if (type === "application/pdf") return { ext, family: "pdf", view: "pdf" };
  if (type.startsWith("text/") || type === "application/json") {
    return { ext, family: "text", view: "text" };
  }
  return { ext, family: "other" };
}
