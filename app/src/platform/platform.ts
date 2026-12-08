// What the app needs of where it runs: a browser, or a desktop shell.
export interface Platform {
  // What the app kept on this device under the name, if anything.
  read(name: string): string | null;
  // Keeps the text on this device under the name.
  write(name: string, text: string): void;
}
