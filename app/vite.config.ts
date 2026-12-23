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
                // What reads the parts that are read when they are
                // needed. Left to itself it is with the first such part
                // that reads parts of its own, as the editor does its
                // languages, and the app would read that part as it
                // starts.
                name: "parts",
                test: /vite\/preload-helper/,
              },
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
                // The editor without its languages, each of which is
                // read when a file in it opens.
                name: "editor",
                test: /node_modules[\\/](@codemirror[\\/](state|view|commands|language|language-data|search|autocomplete|lint)|@lezer[\\/](common|highlight|lr)|@marijn|style-mod|w3c-keyname|crelt)[\\/]/,
              },
              {
                // A2UI, which the app reads with the first surface that an
                // agent draws.
                name: "a2ui",
                test: /node_modules[\\/](@a2ui|@lit|lit|lit-html|lit-element|@preact[\\/]signals-core|zod|zod-to-json-schema|validate-color|markdown-it|linkify-it|mdurl|uc\.micro|punycode\.js|clsx)[\\/]/,
              },
              {
                name: "libraries",
                test: /node_modules[\\/](?!(oauth4webapi|@codemirror|@lezer)[\\/])/,
              },
            ],
          },
        },
      },
    },
    server: {
      proxy: api ? { "/v1": passOn, "/a2a": passOn } : undefined,
      // A test compares the app's catalog with the one that agents are told
      // of, which is outside the app.
      fs: mode === "test" ? { allow: [".", "../runner/a2ui"] } : undefined,
    },
    test: {
      environment: "happy-dom",
      setupFiles: ["src/test.setup.ts"],
      // Some tests walk through a whole screen, which takes seconds while
      // the other files run beside them.
      testTimeout: 15_000,
    },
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
