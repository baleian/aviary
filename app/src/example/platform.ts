import type { Platform } from "../platform/platform.ts";
import { exampleFetch } from "./fetch.ts";
import { approve } from "./provider.ts";
import { exampleShell } from "./shell.ts";

// The platform with the example installation for a server. A person who
// leaves to sign in comes back at once, signed in.
export function onExample(platform: Platform): Platform {
  return {
    ...platform,
    fetch: exampleFetch,
    socket: exampleShell,
    client: async () => null,
    leave: (url) => platform.leave(approve(url)),
  };
}
