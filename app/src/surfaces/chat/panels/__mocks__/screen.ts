import type { Told } from "../screen.ts";

// A screen for tests, where no terminal draws: what is written to it is the
// text of its host, and a test types on it as the person would.
export class Screen {
  readonly columns = 80;
  readonly rows = 24;
  focused = false;
  readonly #host: HTMLElement;
  readonly #told: Told;

  constructor(host: HTMLElement, told: Told) {
    this.#host = host;
    this.#told = told;
  }

  write(bytes: Uint8Array) {
    this.#host.append(new TextDecoder().decode(bytes));
  }

  focus() {
    this.focused = true;
  }

  reset() {
    this.#host.textContent = "";
  }

  dispose() {}

  type(text: string) {
    this.#told.typed(text);
  }

  resize(columns: number, rows: number) {
    this.#told.sized(columns, rows);
  }
}

// The screens that were made, the newest last.
export const screens: Screen[] = [];

export async function screenIn(host: HTMLElement, told: Told): Promise<Screen> {
  const screen = new Screen(host, told);
  screens.push(screen);
  return screen;
}
