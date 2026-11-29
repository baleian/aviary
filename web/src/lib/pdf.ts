import { getDocument, GlobalWorkerOptions, type RenderTask } from "pdfjs-dist";

// PDF.js parses documents in a worker, which starts when this module is
// imported. The web UI imports the module only to show a PDF.
GlobalWorkerOptions.workerPort = new Worker(
  new URL("pdfjs-dist/build/pdf.worker.min.mjs", import.meta.url),
  { type: "module" },
);

// A page being rendered.
export interface Drawing {
  done: Promise<void>;
  cancel(): void;
}

// An open PDF.
export interface Pages {
  count: number;
  // The first page's width divided by its height.
  ratio: number;
  // draw renders a page, numbered from 1, on canvas at width pixels. done
  // rejects if the page cannot be rendered or cancel stopped it.
  draw(page: number, canvas: HTMLCanvasElement, width: number): Drawing;
  // close releases the document and anything being rendered from it.
  close(): void;
}

// Where the web UI serves the files that PDF.js loads on demand: see
// vite.config.ts.
const DATA = "/pdfjs/";

// open opens a PDF. It fails if PDF.js cannot read the file.
export async function open(file: Blob): Promise<Pages> {
  const task = getDocument({
    data: new Uint8Array(await file.arrayBuffer()),
    cMapUrl: DATA + "cmaps/",
    standardFontDataUrl: DATA + "standard_fonts/",
    wasmUrl: DATA + "wasm/",
    // The web UI's content security policy does not allow compiling
    // WebAssembly, so the decoders run as JavaScript.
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
