import type { Told } from "../editor.ts";

// An editor for tests, where the real one draws nothing: a field that a
// test reads and writes in as the person would, and that saves with
// Control and S.
export class Editor {
  readonly language = "Plain text";
  readonly #field: HTMLTextAreaElement;

  constructor(
    host: HTMLElement,
    name: string,
    text: string,
    locked: boolean,
    told: Told,
  ) {
    this.#field = document.createElement("textarea");
    this.#field.setAttribute("aria-label", name);
    this.#field.value = text;
    this.#field.readOnly = locked;
    this.#field.addEventListener("input", () =>
      told.changed(this.#field.value),
    );
    this.#field.addEventListener("keydown", (event) => {
      if (event.key === "s" && (event.ctrlKey || event.metaKey)) {
        event.preventDefault();
        told.saved();
      }
    });
    told.position({ line: 1, column: 1, lines: text.split("\n").length });
    host.append(this.#field);
  }

  put(text: string) {
    this.#field.value = text;
  }

  lock(locked: boolean) {
    this.#field.readOnly = locked;
  }

  find() {
    this.focus();
  }
  wrap(enabled: boolean) {
    this.#field.wrap = enabled ? "soft" : "off";
  }

  focus() {
    this.#field.focus();
  }

  dispose() {
    this.#field.remove();
  }
}
