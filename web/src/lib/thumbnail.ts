import type { Kind } from "./files.ts";

// The thumbnail's side in pixels, larger than its tile so that it stays sharp
// on high-density screens.
const SIDE = 96;

// thumbnail renders a square thumbnail of a file: the center of an image, or
// the top of a PDF's first page. It returns a data URL, or null if the
// browser cannot render the file.
export async function thumbnail(
  file: Blob,
  kind: Kind,
): Promise<string | null> {
  try {
    if (kind.view === "pdf") return await ofPage(file);
    if (kind.view === "image") return await ofPicture(file, kind.type);
  } catch {
    // The file does not match its name, or the browser cannot render it.
  }
  return null;
}

async function ofPicture(file: Blob, type = ""): Promise<string | null> {
  // Render the file as the type that its name gives, whatever type it came
  // with.
  const address = URL.createObjectURL(file.slice(0, file.size, type));
  try {
    const picture = new Image();
    picture.src = address;
    await picture.decode();
    return square(picture, picture.naturalWidth, picture.naturalHeight, 0.5);
  } finally {
    URL.revokeObjectURL(address);
  }
}

async function ofPage(file: Blob): Promise<string | null> {
  const { open } = await import("./pdf.ts");
  const pages = await open(file);
  try {
    const canvas = document.createElement("canvas");
    await pages.draw(1, canvas, 2 * SIDE).done;
    return square(canvas, canvas.width, canvas.height, 0);
  } finally {
    pages.close();
  }
}

// square crops a picture to a square: from the top if at is 0, and from the
// middle if at is 0.5.
function square(
  picture: CanvasImageSource,
  width: number,
  height: number,
  at: number,
): string | null {
  if (!width || !height) return null;
  const canvas = document.createElement("canvas");
  canvas.width = canvas.height = SIDE;
  const context = canvas.getContext("2d");
  if (!context) return null;
  const scale = SIDE / Math.min(width, height);
  context.imageSmoothingQuality = "high";
  context.drawImage(
    picture,
    (SIDE - width * scale) / 2,
    (SIDE - height * scale) * at,
    width * scale,
    height * scale,
  );
  return canvas.toDataURL("image/webp", 0.85);
}
