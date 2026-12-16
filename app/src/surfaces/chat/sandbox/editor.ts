import {
  defaultKeymap,
  history,
  historyKeymap,
  indentWithTab,
} from "@codemirror/commands";
import {
  bracketMatching,
  HighlightStyle,
  indentOnInput,
  LanguageDescription,
  syntaxHighlighting,
} from "@codemirror/language";
import { languages } from "@codemirror/language-data";
import {
  highlightSelectionMatches,
  openSearchPanel,
  search,
  searchKeymap,
} from "@codemirror/search";
import { Compartment, EditorState, Text, Transaction } from "@codemirror/state";
import {
  drawSelection,
  EditorView,
  highlightActiveLine,
  highlightActiveLineGutter,
  highlightSpecialChars,
  keymap,
  lineNumbers,
} from "@codemirror/view";
import { tags } from "@lezer/highlight";
import { changeOf, separatorOf } from "./fileText.ts";

// The text as it changes, requests to save, and the cursor's position.
export interface Told {
  changed: (text: string) => void;
  saved: () => void;
  position: (at: { line: number; column: number; lines: number }) => void;
}

// The colors are the app's, so that the text follows its theme.
const look = EditorView.theme({
  "&": {
    height: "100%",
    color: "var(--ink-1)",
    backgroundColor: "transparent",
  },
  "&.cm-focused": { outline: "none" },
  ".cm-scroller": {
    minHeight: 0,
    font: "var(--text-code)",
    fontVariantLigatures: "none",
    letterSpacing: "0",
    overflow: "auto",
  },
  ".cm-content": { padding: "12px 0 24px", caretColor: "var(--ink-1)" },
  ".cm-cursor": { borderLeftColor: "var(--ink-1)" },
  ".cm-line": { padding: "0 16px 0 12px" },
  ".cm-activeLine": { backgroundColor: "var(--fill)" },
  ".cm-activeLineGutter": {
    backgroundColor: "var(--sky-wash)",
    color: "var(--sky-deep)",
  },
  ".cm-gutters": {
    backgroundColor: "var(--sheet)",
    color: "var(--ink-3)",
    borderRight: "1px solid var(--line)",
  },
  ".cm-lineNumbers .cm-gutterElement": {
    padding: "0 10px 0 12px",
    minWidth: "40px",
  },
  ".cm-selectionBackground, &.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground":
    { backgroundColor: "var(--sky-wash)" },
  ".cm-selectionMatch": { backgroundColor: "var(--fill-2)" },
  ".cm-matchingBracket": { backgroundColor: "var(--fill-2)" },
  ".cm-searchMatch": {
    backgroundColor: "var(--fill-2)",
    outline: "1px solid var(--line-2)",
  },
  ".cm-searchMatch.cm-searchMatch-selected": {
    backgroundColor: "var(--sky-wash)",
    outline: "1px solid var(--sky)",
  },
  ".cm-panels": {
    flexShrink: 0,
    maxHeight: "55%",
    overflowY: "auto",
    backgroundColor: "var(--sheet)",
    color: "var(--ink-2)",
  },
  ".cm-panels.cm-panels-top": { borderBottom: "1px solid var(--line)" },
  // CodeMirror inserts a line break before Replace in editable files.
  // Keep the controls in normal inline flow so it holds at any width.
  ".cm-panel.cm-search": {
    padding: "4px 28px 4px 12px",
    font: "var(--text-small)",
    "& > .cm-textfield, & > .cm-button, & > label": {
      margin: "2px 6px 2px 0",
      verticalAlign: "middle",
    },
    "& label": {
      display: "inline-flex",
      alignItems: "center",
      fontSize: "inherit",
      gap: "4px",
      color: "var(--ink-2)",
      height: "26px",
    },
    "& input[type=checkbox]": { margin: 0, accentColor: "var(--sky)" },
    "& .cm-textfield": {
      width: "clamp(64px, 100% - 164px, 195px)",
      height: "26px",
    },
    "& .cm-textfield:focus": { outline: "1px solid var(--sky)" },
    "& .cm-button": { textTransform: "capitalize", fontWeight: "500" },
    "& [name=close]:hover": { backgroundColor: "var(--fill)" },
    "& [name=close]": {
      top: "8px",
      right: "6px",
      width: "20px",
      height: "20px",
      borderRadius: "var(--r-chip)",
      color: "var(--ink-3)",
      font: "16px/1 var(--sans)",
      cursor: "default",
    },
  },
  ".cm-textfield": {
    backgroundColor: "var(--sheet)",
    color: "var(--ink-1)",
    border: "1px solid var(--line-2)",
    borderRadius: "var(--r-chip)",
    maxWidth: "100%",
    padding: "4px 6px",
    font: "var(--text-small)",
  },
  ".cm-button": {
    backgroundImage: "none",
    backgroundColor: "var(--fill)",
    color: "var(--ink-1)",
    border: "0",
    borderRadius: "var(--r-chip)",
    padding: "5px 8px",
    "&:hover": { backgroundColor: "var(--fill-2)" },
    font: "var(--text-small)",
  },
});

// Keep punctuation quiet and make declarations, values and comments distinct.
const colors = HighlightStyle.define([
  {
    tag: [
      tags.keyword,
      tags.modifier,
      tags.operatorKeyword,
      tags.tagName,
      tags.typeName,
      tags.heading,
    ],
    color: "light-dark(#7443ae,#c9a1ff)",
    fontWeight: "500",
  },
  {
    tag: [tags.number, tags.bool, tags.null, tags.atom, tags.link],
    color: "var(--sky-deep)",
  },
  {
    tag: [tags.comment, tags.meta, tags.processingInstruction],
    color: "var(--ink-3)",
  },
  {
    tag: [tags.string, tags.special(tags.string), tags.regexp],
    color: "var(--green-ink)",
  },
  { tag: tags.emphasis, fontStyle: "italic" },
  { tag: tags.strong, fontWeight: "500" },
  { tag: tags.inserted, color: "var(--green-ink)" },
  { tag: [tags.deleted, tags.invalid], color: "var(--red-ink)" },
]);

// Where the text of a file is read and written: with the numbers of its
// lines, the colors of the language that its name tells, and a search. It
// tells what the person writes, and when they ask for it to be saved with
// the keys that save. The lines of the text end as they did when it was
// put there, also the lines that are written.
export class Editor {
  readonly #view: EditorView;
  readonly language: string;
  readonly #wrapping = new Compartment();
  readonly #locked = new Compartment();
  readonly #ends = new Compartment();
  #separator: string;
  // Whether the text is put there by the app, and not written.
  #putting = false;

  constructor(
    host: HTMLElement,
    name: string,
    text: string,
    locked: boolean,
    told: Told,
  ) {
    const language = new Compartment();
    this.#separator = separatorOf(text);
    this.#view = new EditorView({
      parent: host,
      state: EditorState.create({
        doc: Text.of(text.split(this.#separator)),
        extensions: [
          this.#ends.of(EditorState.lineSeparator.of(this.#separator)),
          lineNumbers(),
          highlightActiveLine(),
          highlightActiveLineGutter(),
          this.#wrapping.of([]),
          highlightSpecialChars(),
          history(),
          drawSelection(),
          indentOnInput(),
          bracketMatching(),
          syntaxHighlighting(colors),
          highlightSelectionMatches(),
          search({ top: true }),
          keymap.of([
            {
              key: "Mod-s",
              run: () => {
                told.saved();
                return true;
              },
            },
            ...searchKeymap,
            ...historyKeymap,
            ...defaultKeymap,
            indentWithTab,
          ]),
          EditorView.updateListener.of((update) => {
            if (update.docChanged || update.selectionSet) {
              const { doc, selection } = update.state;
              const line = doc.lineAt(selection.main.head);
              told.position({
                line: line.number,
                column: selection.main.head - line.from + 1,
                lines: doc.lines,
              });
            }
            if (update.docChanged && !this.#putting) {
              told.changed(update.state.sliceDoc());
            }
          }),
          EditorView.contentAttributes.of({ "aria-label": name }),
          this.#locked.of(lock(locked)),
          language.of([]),
          look,
        ],
      }),
    });
    // The language is read once the name tells one. A notebook is JSON.
    const known = LanguageDescription.matchFilename(
      languages,
      name.endsWith(".ipynb") ? "notebook.json" : name,
    );
    this.language = known?.name ?? "Plain text";
    told.position({ line: 1, column: 1, lines: this.#view.state.doc.lines });
    void known?.load().then(
      (support) =>
        this.#view.dispatch({ effects: language.reconfigure(support) }),
      () => {},
    );
  }

  // Puts the text in the place of what the editor has, as when the file
  // was read again: only where the two differ, so that the place where
  // the person reads stays.
  put(text: string) {
    const { state } = this.#view;
    const separator = separatorOf(text);
    const lines = text.split(separator);
    const unwritten = Transaction.addToHistory.of(false);
    this.#putting = true;
    try {
      if (separator !== this.#separator) {
        this.#separator = separator;
        this.#view.dispatch({
          changes: { from: 0, to: state.doc.length, insert: Text.of(lines) },
          effects: this.#ends.reconfigure(
            EditorState.lineSeparator.of(separator),
          ),
          annotations: unwritten,
        });
        return;
      }
      // Where a line ends counts as one character in an editor.
      const change = changeOf(state.doc.toString(), lines.join("\n"));
      if (change) {
        this.#view.dispatch({
          changes: {
            from: change.from,
            to: change.to,
            insert: Text.of(change.insert.split("\n")),
          },
          annotations: unwritten,
        });
      }
    } finally {
      this.#putting = false;
    }
  }

  // Whether the text can only be read.
  lock(locked: boolean) {
    this.#view.dispatch({ effects: this.#locked.reconfigure(lock(locked)) });
  }

  find() {
    openSearchPanel(this.#view);
  }

  wrap(enabled: boolean) {
    this.#view.dispatch({
      effects: this.#wrapping.reconfigure(
        enabled ? EditorView.lineWrapping : [],
      ),
    });
  }

  focus() {
    this.#view.focus();
  }

  dispose() {
    this.#view.destroy();
  }
}

// A text that is only read can still be searched and chosen: it takes
// the focus all the same, for the keys that search.
function lock(locked: boolean) {
  return [
    EditorState.readOnly.of(locked),
    EditorView.editable.of(!locked),
    EditorView.contentAttributes.of(locked ? { tabindex: "0" } : {}),
  ];
}
