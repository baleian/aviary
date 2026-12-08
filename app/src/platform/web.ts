import type { Platform } from "./platform.ts";

// The app in a browser. What it keeps is in the browser's storage for the
// app's address, and it keeps nothing where the browser gives it none.
export const web: Platform = {
  read(name) {
    try {
      return localStorage.getItem(name);
    } catch {
      return null;
    }
  },
  write(name, text) {
    try {
      localStorage.setItem(name, text);
    } catch {
      // Not kept.
    }
  },
};
