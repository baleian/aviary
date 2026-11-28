import { type Kind, kindOf } from "../../../lib/files.ts";
import type { IconName } from "../../../ui/icons.ts";

// How a workspace file is shown: as source, or rendered.
export type Look = "code" | "markdown" | "page" | "image" | "pdf";

export interface Sort {
  kind: Kind;
  // Unset when the name does not tell; such a file shows as code if it turns
  // out to be text.
  look?: Look;
  // Whether a rendered file can also be shown as source.
  written: boolean;
  glyph: IconName;
}

// Extensions of code and data files, which get the code glyph.
const CODE = new Set(
  (
    "json jsonl yaml yml toml xml html htm css scss js mjs cjs jsx ts tsx py " +
    "go rs java kt c h cc cpp hpp cs rb php swift sh bash zsh sql tf proto " +
    "graphql gradle ipynb"
  ).split(" "),
);

// sortOf returns how a file is shown, judging by its name.
export function sortOf(name: string): Sort {
  const kind = kindOf(name);
  const { ext } = kind;
  if (ext === "md" || ext === "markdown")
    return { kind, look: "markdown", written: true, glyph: "doc" };
  if (ext === "html" || ext === "htm")
    return { kind, look: "page", written: true, glyph: "code" };
  if (kind.view === "image")
    return { kind, look: "image", written: ext === "svg", glyph: "image" };
  if (kind.view === "pdf")
    return { kind, look: "pdf", written: false, glyph: "doc" };
  if (kind.view === "text" || ext === "ipynb")
    return {
      kind,
      look: "code",
      written: false,
      glyph: CODE.has(ext) ? "code" : "doc",
    };
  // Anything else has no look: it shows as code only if it turns out to be
  // text.
  return { kind, written: false, glyph: "file" };
}

// How many bytes from the start of a file are read to tell whether it is text.
export const SNIFFED = 8192;

// isText reports whether the bytes look like text: no zero byte among the
// first SNIFFED.
export async function isText(bytes: Blob): Promise<boolean> {
  const read = new Uint8Array(await bytes.slice(0, SNIFFED).arrayBuffer());
  return !read.includes(0);
}
