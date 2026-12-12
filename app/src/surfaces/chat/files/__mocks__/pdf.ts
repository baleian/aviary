import type { Pages } from "../pdf.ts";

// A PDF for tests, where none is read or drawn: it has as many pages as
// its bytes have "/Type /Page " in them.
export async function open(file: Blob): Promise<Pages> {
  const count = (await file.text()).split("/Type /Page ").length - 1;
  if (count === 0) throw new Error("not a PDF");
  return {
    count,
    ratio: 612 / 792,
    draw: () => ({ done: Promise.resolve(), cancel() {} }),
    close() {},
  };
}
