// What the app needs of where it runs: a browser, or a desktop shell.
export interface Platform {
  // The address of the server's API. It is empty in a browser, where the
  // API is at the app's own address: what serves the app passes requests on.
  server: string;
  // Sends a request, to the server or to an identity provider.
  fetch: typeof fetch;
  // The settings of the app on this device.
  settings: Store;
  // What a sign-in leaves, such as tokens. A browser holds it for as long
  // as its tab.
  secrets: Store;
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
