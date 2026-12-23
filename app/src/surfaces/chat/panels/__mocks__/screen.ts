import type { Told } from "../screen.ts";

// A screen for tests, where no terminal draws: what is written to it is the
// text of its host, and a test types on it as the person would.
export class Screen {
  columns = 80;
  rows = 24;
  aboveBottom = false;
  readonly #listeners = new Set<() => void>();
  readonly watch = (changed: () => void) => {
    this.#listeners.add(changed);
    return () => void this.#listeners.delete(changed);
  };
  #report?: (event: { resultIndex: number; resultCount: number }) => void;
  results(tell: (event: { resultIndex: number; resultCount: number }) => void) {
    this.#report = tell;
    return () => {
      this.#report = undefined;
    };
  }
  output() {
    return this.#host.textContent ?? "";
  }
  find(words: string) {
    const count = words
      ? this.output().toLowerCase().split(words.toLowerCase()).length - 1
      : 0;
    this.#report?.({ resultCount: count, resultIndex: count - 1 });
  }
  latest() {
    this.scroll(false);
    this.focus();
  }
  scroll(aboveBottom: boolean) {
    this.aboveBottom = aboveBottom;
    for (const change of this.#listeners) change();
  }
  focused = false;
  readonly #host: HTMLElement;
  readonly #told?: Told;
  full = false;

  constructor(host: HTMLElement, told?: Told) {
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

  replace(output: Uint8Array[]) {
    this.reset();
    for (const bytes of output) this.write(bytes);
  }

  dispose() {}

  type(text: string) {
    this.#told?.typed(text);
  }

  resize(columns: number, rows: number) {
    this.columns = columns;
    this.rows = rows;
    this.#told?.sized(columns, rows);
    for (const change of this.#listeners) change();
  }
}

// The screens that were made, the newest last.
export const screens: Screen[] = [];

export async function screenIn(
  host: HTMLElement,
  told?: Told,
): Promise<Screen> {
  const screen = new Screen(host, told);
  screens.push(screen);
  return screen;
}
