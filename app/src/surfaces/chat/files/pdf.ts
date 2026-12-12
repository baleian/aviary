import { getDocument, GlobalWorkerOptions, type RenderTask } from "pdfjs-dist";

// PDF.js reads documents in a worker, which starts when this module is
// read. The app reads the module only to show a PDF.
GlobalWorkerOptions.workerPort = new Worker(
  new URL("pdfjs-dist/build/pdf.worker.min.mjs", import.meta.url),
  { type: "module" },
);

// A page as it is drawn.
export interface Drawing {
  done: Promise<void>;
  cancel(): void;
}

// A PDF that is open.
export interface Pages {
  count: number;
  // How wide the first page is for its height.
  ratio: number;
  // Draws a page, by its number from 1, on the canvas, as wide as the
  // pixels. done rejects if the page cannot be drawn, or cancel stopped it.
  draw(page: number, canvas: HTMLCanvasElement, width: number): Drawing;
  // Lets go of the document, and of what is drawn of it.
  close(): void;
}

// Where the app serves what PDF.js reads as it needs it: see
// vite.config.ts.
const data = "/pdfjs/";

// Opens a PDF. It rejects if PDF.js cannot read the file.
export async function open(file: Blob): Promise<Pages> {
  const task = getDocument({
    data: new Uint8Array(await file.arrayBuffer()),
    cMapUrl: `${data}cmaps/`,
    standardFontDataUrl: `${data}standard_fonts/`,
    wasmUrl: `${data}wasm/`,
    // The decoders run as JavaScript, so that a policy of what serves the
    // app need not let it compile WebAssembly.
    useWasm: false,
  });
  const document = await task.promise;
  const first = (await document.getPage(1)).getViewport({ scale: 1 });
  return {
    count: document.numPages,
    ratio: first.width / first.height,
    draw(number, canvas, width) {
      let rendering: RenderTask | undefined;
      let cancelled = false;
      const draw = async () => {
        const page = await document.getPage(number);
        if (cancelled) throw new Error("cancelled");
        const scale = width / page.getViewport({ scale: 1 }).width;
        const viewport = page.getViewport({ scale });
        canvas.width = Math.round(viewport.width);
        canvas.height = Math.round(viewport.height);
        rendering = page.render({ canvas, viewport });
        await rendering.promise;
      };
      return {
        done: draw(),
        cancel() {
          cancelled = true;
          rendering?.cancel();
        },
      };
    },
    close: () => void task.destroy(),
  };
}
