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

// AVIARY_API is the API that the development server proxies /v1 and /a2a to,
// such as http://localhost:8080. Without it or AVIARY_PUBLIC_API, the
// development server runs the web UI on the mock backend in the browser.
//
// AVIARY_PUBLIC_API is an API that the browser calls directly, at another
// origin. It must allow the web UI's origin.
//
// If the API authenticates callers, AVIARY_OIDC_ISSUER and
// AVIARY_OIDC_CLIENT_ID name the OpenID Connect issuer and client to sign in
// with, and AVIARY_OIDC_SCOPES the scopes to request (default
// "openid profile email").
export default defineConfig(({ command, mode }) => {
  const env = loadEnv(mode, process.cwd(), "AVIARY_");
  const api = env.AVIARY_API;
  // Tests always use the mock backend, whatever the environment says. A
  // build never does.
  const fake =
    mode === "test" || (command === "serve" && !api && !env.AVIARY_PUBLIC_API);
  return {
    plugins: [react(), settings(env), framed(), pdfData()],
    define: { __FAKE_API__: JSON.stringify(fake) },
    // Most licenses of the bundled packages, fonts included, must accompany
    // every copy.
    build: { license: { fileName: "licenses.md" } },
    server: {
      proxy: api ? { "/v1": passOn(api), "/a2a": passOn(api) } : undefined,
    },
    test: {
      // Node's built-in localStorage warns unless it is given a file.
      execArgv: ["--no-experimental-webstorage"],
      setupFiles: ["src/vitest.setup.ts"],
      // Longer than the waits that the setup file allows, so that a wait
      // that fails says what it waited for.
      testTimeout: 30_000,
    },
  };
});

// pdfData serves the files that PDF.js loads on demand at /pdfjs, with their
// licenses: the standard fonts and character maps that a PDF may omit, and
// the image decoders that browsers lack.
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

// settings serves the installation's settings for the web UI at
// /config.json, from the environment.
function settings(env: Record<string, string>): Plugin {
  const body = JSON.stringify({
    api: env.AVIARY_PUBLIC_API ?? "",
    oidc: {
      issuer: env.AVIARY_OIDC_ISSUER ?? "",
      clientId: env.AVIARY_OIDC_CLIENT_ID ?? "",
      scopes: env.AVIARY_OIDC_SCOPES ?? "",
    },
  });
  return {
    name: "aviary-settings",
    configureServer(server) {
      server.middlewares.use("/config.json", (_request, response) => {
        response.setHeader("Content-Type", "application/json");
        response.end(body);
      });
    },
  };
}

// framed sends /sandbox.html with the same policy as the web image's server:
// an opaque origin, and only the web UI may frame it.
function framed(): Plugin {
  const confine: Connect.NextHandleFunction = (request, response, next) => {
    if (request.url?.split("?")[0] === "/sandbox.html") {
      response.setHeader(
        "Content-Security-Policy",
        "sandbox allow-scripts; frame-ancestors 'self'",
      );
    }
    next();
  };
  return {
    name: "aviary-frame",
    configureServer(server) {
      server.middlewares.use(confine);
    },
    configurePreviewServer(server) {
      server.middlewares.use(confine);
    },
  };
}

// passOn returns the proxy options for the API at target.
function passOn(target: string): ProxyOptions {
  return {
    target,
    changeOrigin: true,
    configure(proxy) {
      proxy.on("proxyRes", (answer, _request, response) => {
        // An event stream opens when its headers arrive, which may be long
        // before the first event, so flush them instead of waiting for the
        // first chunk.
        if (answer.headers["content-type"]?.startsWith("text/event-stream")) {
          setImmediate(() => response.flushHeaders());
        }
        // The connection to the API may break in the middle of an answer,
        // as when the API restarts during an event stream. The browser's
        // breaks with it, rather than staying open and silent.
        answer.on("close", () => {
          if (!answer.complete) response.destroy();
        });
      });
    },
  };
}
