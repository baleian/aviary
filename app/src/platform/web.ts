import type { Platform, Store } from "./platform.ts";

// The app in a browser.

// A storage of the browser for the app's address. Where the browser gives
// none, nothing is kept.
function store(storage: () => Storage): Store {
  return {
    read(name) {
      try {
        return storage().getItem(name);
      } catch {
        return null;
      }
    },
    write(name, text) {
      try {
        if (text === null) storage().removeItem(name);
        else storage().setItem(name, text);
      } catch {
        // Not kept.
      }
    },
  };
}

export const web: Platform = {
  get server() {
    return location.origin;
  },
  fetch: (input, init) => fetch(input, init),
  socket: (address, protocols) => new WebSocket(address, protocols),
  settings: store(() => localStorage),
  secrets: store(() => sessionStorage),
  drafts: store(() => sessionStorage),
  // What serves the app may name the client in config.json, beside the app.
  async client() {
    try {
      const response = await fetch("/config.json");
      const config: unknown = response.ok ? await response.json() : null;
      if (
        typeof config === "object" &&
        config !== null &&
        "client_id" in config &&
        typeof config.client_id === "string" &&
        // What serves the app names no client with an empty one.
        config.client_id !== ""
      ) {
        return { client_id: config.client_id };
      }
    } catch {
      // No such file, or not JSON.
    }
    return null;
  },
  get redirectUri() {
    return new URL("/callback", location.origin).href;
  },
  leave(url) {
    location.assign(url);
  },
};
