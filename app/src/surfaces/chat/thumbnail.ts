import type { Kind } from "./files.ts";

// The side of a thumbnail in pixels: more than the tile that shows it, so
// that it stays sharp on a dense screen.
const side = 96;

// A square thumbnail of a file that is a picture, from its middle, as a
// data URL. Null if the browser cannot draw the file.
export async function thumbnail(
  bytes: Blob,
  kind: Kind,
): Promise<string | null> {
  if (kind.view !== "image") return null;
  // Drawn as what its name says it is, whatever type it came with.
  const address = URL.createObjectURL(bytes.slice(0, bytes.size, kind.type));
  try {
    const picture = new Image();
    picture.src = address;
    await picture.decode();
    return square(picture, picture.naturalWidth, picture.naturalHeight);
  } catch {
    // The file is not what its name says, or the browser cannot draw it.
    return null;
  } finally {
    URL.revokeObjectURL(address);
  }
}

// The middle of a picture, as a square.
function square(
  picture: CanvasImageSource,
  width: number,
  height: number,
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
    (side - height * scale) / 2,
    width * scale,
    height * scale,
  );
  return canvas.toDataURL("image/webp", 0.85);
}
