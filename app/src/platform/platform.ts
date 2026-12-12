// How requests are made: as the browser's fetch makes them.
export type Fetch = typeof fetch;

// What the app needs of where it runs: a browser, or a desktop shell.
export interface Platform {
  // The address of the server's API. In a browser it is the app's own:
  // what serves the app passes requests on.
  server: string;
  // Sends a request, to the server or to an identity provider.
  fetch: Fetch;
  // The settings of the app on this device.
  settings: Store;
  // What a sign-in leaves, such as tokens. A browser holds it for as long
  // as its tab.
  secrets: Store;
  // What the person has written and not sent. A browser holds it for as
  // long as its tab, so that it is there after a sign-in.
  drafts: Store;
  // The client of the identity provider with which people sign in here, if
  // it is not the one that the server names.
  client(): Promise<{ client_id: string } | null>;
  // The address to which an identity provider sends a person back.
  redirectUri: string;
  // Leaves the app for a page elsewhere, such as an identity provider's.
  leave(url: URL): void;
}

// Texts under names.
export interface Store {
  read(name: string): string | null;
  // Keeps the text under the name, or nothing if the text is null.
  write(name: string, text: string | null): void;
}
