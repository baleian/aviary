import type { Kind } from "./files.ts";

// The side of a thumbnail in pixels: more than the tile that shows it, so
// that it stays sharp on a dense screen.
const side = 96;

// A square thumbnail of a file, as a data URL: the middle of a picture, or
// the top of the first page of a PDF. Null if the browser cannot draw the
// file.
export async function thumbnail(
  bytes: Blob,
  kind: Kind,
): Promise<string | null> {
  try {
    if (kind.view === "pdf") return await ofPage(bytes);
    if (kind.view === "image") return await ofPicture(bytes, kind.type);
  } catch {
    // The file is not what its name says, or the browser cannot draw it.
  }
  return null;
}

async function ofPicture(bytes: Blob, type = ""): Promise<string | null> {
  // Drawn as what its name says it is, whatever type it came with.
  const address = URL.createObjectURL(bytes.slice(0, bytes.size, type));
  try {
    const picture = new Image();
    picture.src = address;
    await picture.decode();
    return square(picture, picture.naturalWidth, picture.naturalHeight, 0.5);
  } finally {
    URL.revokeObjectURL(address);
  }
}

async function ofPage(bytes: Blob): Promise<string | null> {
  const { open } = await import("./pdf.ts");
  const pages = await open(bytes);
  try {
    const canvas = document.createElement("canvas");
    await pages.draw(1, canvas, 2 * side).done;
    return square(canvas, canvas.width, canvas.height, 0);
  } finally {
    pages.close();
  }
}

// A square of a picture: from its top with 0, and from its middle with
// 0.5.
function square(
  picture: CanvasImageSource,
  width: number,
  height: number,
  from: number,
): string | null {
  if (!width || !height) return null;
  const canvas = document.createElement("canvas");
  canvas.width = canvas.height = side;
  const context = canvas.getContext("2d");
  if (!context) return null;
  const scale = side / Math.min(width, height);
  context.imageSmoothingQuality = "high";
  context.drawImage(
    picture,
    (side - width * scale) / 2,
    (side - height * scale) * from,
    width * scale,
    height * scale,
  );
  return canvas.toDataURL("image/webp", 0.85);
}
