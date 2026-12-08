/// <reference types="vitest/config" />
import react from "@vitejs/plugin-react";
import { defineConfig, loadEnv } from "vite";

// AVIARY_API is the API that the development server passes /v1 and /a2a on
// to, such as http://localhost:8080. Without it, the development server
// serves the app on the example installation in the browser.
export default defineConfig(({ command, mode }) => {
  const api = loadEnv(mode, process.cwd(), "AVIARY_").AVIARY_API;
  // Tests use the example installation too. A build never does.
  const example = mode === "test" || (command === "serve" && !api);
  const passOn = { target: api, changeOrigin: true };
  return {
    plugins: [react()],
    define: { __EXAMPLE__: JSON.stringify(example) },
    // Most licenses of the bundled packages, the typefaces included, must
    // accompany every copy.
    build: { license: { fileName: "licenses.md" } },
    server: { proxy: api ? { "/v1": passOn, "/a2a": passOn } : undefined },
    test: { environment: "happy-dom", setupFiles: ["src/test.setup.ts"] },
  };
});
