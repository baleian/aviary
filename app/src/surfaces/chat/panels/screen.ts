import { FitAddon } from "@xterm/addon-fit";
import {
  SearchAddon,
  type ISearchResultChangeEvent,
} from "@xterm/addon-search";
import { Terminal } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";

// What a screen tells: what the person types on it, and its size in
// columns and rows whenever that changes.
export interface Told {
  typed: (text: string) => void;
  sized: (columns: number, rows: number) => void;
}

// The size of code, which the text on a screen has too.
function textSize(): number {
  const { documentElement: root } = document;
  const font = getComputedStyle(root).getPropertyValue("--text-code");
  return Number.parseFloat(/([\d.]+)px/.exec(font)?.[1] ?? "12");
}

// The colors of a screen, each by the name that the styles around the
// screen give it.
const colors = {
  foreground: "--screen-ink",
  background: "--screen",
  cursor: "--screen-cursor",
  cursorAccent: "--screen",
  selectionBackground: "--screen-chosen",
  selectionInactiveBackground: "--screen-chosen-away",
  scrollbarSliderBackground: "--screen-slider",
  scrollbarSliderHoverBackground: "--screen-slider-near",
  scrollbarSliderActiveBackground: "--screen-slider-near",
  black: "--screen-black",
  red: "--screen-red",
  green: "--screen-green",
  yellow: "--screen-yellow",
  blue: "--screen-blue",
  magenta: "--screen-magenta",
  cyan: "--screen-cyan",
  white: "--screen-white",
  brightBlack: "--screen-black-bright",
  brightRed: "--screen-red-bright",
  brightGreen: "--screen-green-bright",
  brightYellow: "--screen-yellow-bright",
  brightBlue: "--screen-blue-bright",
  brightMagenta: "--screen-magenta-bright",
  brightCyan: "--screen-cyan-bright",
  brightWhite: "--screen-white-bright",
};

// How many lines that scrolled off a screen it keeps: of what a command
// printed there is no other place in the window to read it.
const kept = { shell: 5000, output: 20_000 };

// Where Ctrl+C interrupts and the device has no other key to copy with.
const copiesWithControl = !/Mac|iPhone|iPad/.test(navigator.platform);

// The screen of a terminal, in the element that hosts it: it shows what is
// written to it as a terminal does, and tells what the person types. It is
// as large as its host, in whole columns and rows, and has the typeface and
// the colors of the styles around the host. The host may leave the
// document and come back: the screen goes on taking what is written. With
// no one told, no one types on it: it shows what a command printed, whose
// lines may end as those of a file do.
export class Screen {
  readonly #host: HTMLElement;
  readonly #terminal: Terminal;
  readonly #search = new SearchAddon();
  readonly #fit = new FitAddon();
  readonly #sized: ResizeObserver;
  readonly #themed: MutationObserver;
  readonly #scheme = matchMedia("(prefers-color-scheme: dark)");
  #opened = false;
  #frame?: number;
  // Whether the person is to type on the screen once it is drawn.
  #focusing = false;

  constructor(host: HTMLElement, told?: Told) {
    this.#host = host;
    this.#terminal = new Terminal({
      // Search highlights use xterm's marker and decoration APIs.
      allowProposedApi: true,
      convertEol: !told,
      cursorInactiveStyle: told ? "outline" : "none",
      disableStdin: !told,
      fontSize: textSize(),
      fontWeight: 400,
      fontWeightBold: 500,
      // What a program colors stays readable on either theme.
      minimumContrastRatio: 4.5,
      scrollback: told ? kept.shell : kept.output,
    });
    this.#terminal.loadAddon(this.#fit);
    this.#terminal.loadAddon(this.#search);
    if (told) {
      this.#terminal.onData(told.typed);
      this.#terminal.onResize(({ cols, rows }) => told.sized(cols, rows));
    }
    this.#terminal.attachCustomKeyEventHandler((event) => this.#passes(event));
    // A selection that was cleared would be drawn again when the screen
    // changes its size: the terminal forgets what it drew only for a
    // selection of nothing, which this makes where the cursor is.
    this.#terminal.onSelectionChange(() => {
      if (this.#terminal.hasSelection()) return;
      const { cursorX, cursorY, baseY } = this.#terminal.buffer.active;
      this.#terminal.select(cursorX, baseY + cursorY, 0);
    });
    // The screen fits its host whenever the host has a size: once it is in
    // the document, and as the panel around it is resized.
    // A window resize can move the screen into another split in this
    // same frame. Fit the settled host once, skipping intermediary sizes.
    this.#sized = new ResizeObserver(() => {
      if (this.#frame !== undefined) return;
      this.#frame = requestAnimationFrame(() => {
        this.#frame = undefined;
        this.#fitted();
      });
    });
    this.#sized.observe(host);
    // The colors follow the theme, the person's or the device's, and the
    // text the size that the person chose.
    this.#themed = new MutationObserver(this.#restyle);
    this.#themed.observe(document.documentElement, {
      attributeFilter: ["data-theme", "data-size"],
    });
    this.#scheme.addEventListener("change", this.#restyle);
  }

  get columns(): number {
    return this.#terminal.cols;
  }

  get rows(): number {
    return this.#terminal.rows;
  }

  readonly watch = (changed: () => void) => {
    const resized = this.#terminal.onResize(changed);
    const scrolled = this.#terminal.onScroll(changed);
    return () => {
      resized.dispose();
      scrolled.dispose();
    };
  };

  get aboveBottom() {
    const { viewportY, baseY } = this.#terminal.buffer.active;
    return viewportY < baseY;
  }

  latest() {
    this.#terminal.scrollToBottom();
    this.focus();
  }

  // Whether the screen keeps all the lines that it can.
  get full() {
    const { length } = this.#terminal.buffer.active;
    return length >= this.#terminal.options.scrollback! + this.#terminal.rows;
  }

  // Read scrollback without disturbing a selection or sending a keystroke.
  output() {
    const buffer = this.#terminal.buffer.active;
    let text = "";
    for (let index = 0; index < buffer.length; index++) {
      const line = buffer.getLine(index);
      if (!line) continue;
      if (index && !line.isWrapped) text += "\n";
      text += line.translateToString(!buffer.getLine(index + 1)?.isWrapped);
    }
    return text.trimEnd();
  }

  results(tell: (event: ISearchResultChangeEvent) => void) {
    const listening = this.#search.onDidChangeResults(tell);
    return () => {
      listening.dispose();
      this.#stopFinding();
    };
  }

  find(words: string, direction: "next" | "previous" | "first") {
    if (!words) return this.#stopFinding();
    const options = {
      incremental: direction === "first",
      decorations: {
        matchBorder: "#bd912d",
        matchOverviewRuler: "#bd912d",
        activeMatchBorder: "#2e90fa",
        activeMatchColorOverviewRuler: "#2e90fa",
      },
    };
    if (direction === "next") this.#search.findNext(words, options);
    else this.#search.findPrevious(words, options);
  }

  #stopFinding() {
    this.#search.clearDecorations();
    this.#terminal.clearSelection();
  }

  write(bytes: Uint8Array) {
    this.#terminal.write(bytes);
  }

  // Shows other output, where what it showed was as far from the end.
  replace(output: Uint8Array[]) {
    const { viewportY, baseY } = this.#terminal.buffer.active;
    this.reset();
    for (const bytes of output) this.#terminal.write(bytes);
    this.#terminal.write("", () => {
      const { active } = this.#terminal.buffer;
      this.#terminal.scrollToLine(
        Math.max(active.baseY + viewportY - baseY, 0),
      );
    });
  }

  // Has the person type on the screen, once it is drawn.
  focus() {
    if (this.#opened) this.#terminal.focus();
    else this.#focusing = true;
  }

  // Clears the screen and what scrolled off it, for another command.
  reset() {
    this.#stopFinding();
    this.#terminal.reset();
  }

  dispose() {
    this.#sized.disconnect();
    if (this.#frame !== undefined) cancelAnimationFrame(this.#frame);
    this.#themed.disconnect();
    this.#scheme.removeEventListener("change", this.#restyle);
    this.#terminal.dispose();
  }

  #fitted() {
    const { width, height } = this.#host.getBoundingClientRect();
    // Inactive panels share an invisible strip while the workspace
    // rearranges. Fitting to that temporary width clips the prompt.
    if (
      !this.#host.isConnected ||
      width === 0 ||
      height === 0 ||
      getComputedStyle(this.#host).visibility === "hidden"
    )
      return;
    if (!this.#opened) {
      // The typeface and the height of a line are the host's.
      const { fontFamily, lineHeight } = getComputedStyle(this.#host);
      this.#terminal.options.fontFamily = fontFamily;
      this.#terminal.options.lineHeight = linesOf(
        fontFamily,
        parseFloat(lineHeight),
      );
      this.#terminal.open(this.#host);
      this.#opened = true;
      if (this.#focusing) this.#terminal.focus();
    }
    // The host may have come back under another theme.
    this.#restyle();
    this.#fit.fit();
  }

  readonly #restyle = () => {
    if (!this.#opened || !this.#host.isConnected) return;
    // A color is read as what it comes to on an element: its name alone
    // may stand for a color of each theme.
    const probe = this.#host.appendChild(document.createElement("i"));
    const theme = Object.fromEntries(
      Object.entries(colors).map(([part, name]) => {
        probe.style.color = `var(${name})`;
        return [part, getComputedStyle(probe).color];
      }),
    );
    probe.remove();
    const now = this.#terminal.options.theme as Record<string, string>;
    if (Object.entries(theme).some(([part, color]) => now?.[part] !== color)) {
      this.#terminal.options.theme = theme;
    }
    const size = textSize();
    if (this.#terminal.options.fontSize !== size) {
      this.#terminal.options.fontSize = size;
      this.#fit.fit();
    }
  };

  // Whether the terminal takes the key. Where Ctrl+C interrupts, it copies
  // instead while something is selected, and Ctrl+V pastes: the browser
  // does both if the terminal leaves it the key.
  #passes(event: KeyboardEvent): boolean {
    if (
      !copiesWithControl ||
      event.type !== "keydown" ||
      !event.ctrlKey ||
      event.altKey ||
      event.metaKey
    ) {
      return true;
    }
    const key = event.key.toLowerCase();
    if (key === "v") return false;
    if (key !== "c" || !this.#terminal.hasSelection()) return true;
    // Once it is copied, the next Ctrl+C interrupts.
    setTimeout(() => this.#terminal.clearSelection());
    return false;
  }
}

// The screen in the host, once the typeface of the host's styles is read:
// a screen measures its letters when it first draws.
export async function screenIn(
  host: HTMLElement,
  told?: Told,
): Promise<Screen> {
  await document.fonts
    .load(getComputedStyle(host).font || "12px monospace")
    .catch(() => {});
  return new Screen(host, told);
}

// What a line is to the height of its letters, for lines of the height in
// pixels: a terminal takes the height of a line as that.
function linesOf(family: string, line: number): number {
  const context = document.createElement("canvas").getContext("2d");
  if (!context || !(line > 0)) return 1.2;
  context.font = `12px ${family}`;
  const { fontBoundingBoxAscent, fontBoundingBoxDescent } =
    context.measureText("W");
  const letters = Math.ceil(fontBoundingBoxAscent + fontBoundingBoxDescent);
  return letters > 0 ? Math.max(1, (line + 0.01) / letters) : 1.2;
}
