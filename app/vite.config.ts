import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

export default defineConfig({
  plugins: [react()],
  // Most licenses of the bundled packages, the typefaces included, must
  // accompany every copy.
  build: { license: { fileName: "licenses.md" } },
});
