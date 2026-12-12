/// <reference types="vitest/config" />
import react from "@vitejs/plugin-react";
import {
  type Connect,
  defineConfig,
  loadEnv,
  type Plugin,
  type ProxyOptions,
} from "vite";
import { viteStaticCopy } from "vite-plugin-static-copy";

// AVIARY_API is the API that the development server passes /v1 and /a2a on
// to, such as http://localhost:8080. Without it, the development server
// serves the app on the example installation in the browser.
//
// AVIARY_CLIENT_ID is the client of the identity provider with which people
// sign in to the app, if it is not the one that the API names for
// command-line tools.
export default defineConfig(({ command, mode }) => {
  const env = loadEnv(mode, process.cwd(), "AVIARY_");
  const api = env.AVIARY_API;
  // Tests use the example installation too. A build never does.
  const example = mode === "test" || (command === "serve" && !api);
  const passOn: ProxyOptions = {
    target: api,
    changeOrigin: true,
    // A terminal is a WebSocket, which the API takes only from a page of
    // its own address. A page that this server serves is one for it, as
    // this server stands for the API there.
    ws: true,
    configure: (proxy) =>
      proxy.on("proxyReqWs", (passed, request) => {
        const { origin, host } = request.headers;
        if (origin && URL.canParse(origin) && new URL(origin).host === host) {
          passed.setHeader("origin", new URL(api!).origin);
        }
      }),
  };
  return {
    plugins: [react(), config(env.AVIARY_CLIENT_ID), pdfData()],
    define: { __EXAMPLE__: JSON.stringify(example) },
    build: {
      // Most licenses of the bundled packages, the typefaces included, must
      // accompany every copy.
      license: { fileName: "licenses.md" },
      // The libraries are apart from the app, which changes more often: a
      // browser keeps them from one release of the app to the next. What
      // the app reads only when it is needed stays apart from both.
      rolldownOptions: {
        output: {
          codeSplitting: {
            groups: [
              {
                name: "react",
                test: /node_modules[\\/](react|react-dom|scheduler)[\\/]/,
              },
              {
                name: "a2a",
                test: /node_modules[\\/](@a2a-js|jose)[\\/]/,
              },
              {
                name: "panels",
                test: /node_modules[\\/]react-resizable-panels[\\/]/,
              },
              {
                name: "markdown",
                test: /node_modules[\\/](react-markdown|remark-[^\\/]+|rehype-[^\\/]+|micromark[^\\/]*|mdast-[^\\/]+|hast-[^\\/]+|unist-[^\\/]+|unified|vfile[^\\/]*|lowlight|highlight\.js)[\\/]/,
              },
              {
                name: "pdf",
                test: /node_modules[\\/]pdfjs-dist[\\/]/,
              },
              {
                name: "terminal",
                test: /node_modules[\\/]@xterm[\\/]/,
              },
              {
                name: "libraries",
                test: /node_modules[\\/](?!oauth4webapi[\\/])/,
              },
            ],
          },
        },
      },
    },
    server: { proxy: api ? { "/v1": passOn, "/a2a": passOn } : undefined },
    test: { environment: "happy-dom", setupFiles: ["src/test.setup.ts"] },
  };
});

// Serves what PDF.js reads as it needs it at /pdfjs, with its licenses:
// the typefaces and character maps that a PDF may leave out, and the
// decoders of pictures that browsers lack.
function pdfData() {
  const from = "node_modules/pdfjs-dist/";
  const data = [
    "cmaps/*",
    "standard_fonts/*",
    "wasm/*{_nowasm_fallback.js,JBIG2,OPENJPEG}",
  ];
  return viteStaticCopy({
    targets: data.map((files) => ({
      src: from + files,
      dest: "pdfjs",
      rename: { stripBase: 2 },
    })),
  });
}

// Serves config.json, in which what serves the app names the client.
function config(clientId: string | undefined): Plugin {
  const serve: Connect.NextHandleFunction = (_request, response) => {
    response.setHeader("content-type", "application/json");
    response.end(JSON.stringify(clientId ? { client_id: clientId } : {}));
  };
  return {
    name: "aviary-config",
    configureServer: (server) =>
      void server.middlewares.use("/config.json", serve),
    configurePreviewServer: (server) =>
      void server.middlewares.use("/config.json", serve),
  };
}
