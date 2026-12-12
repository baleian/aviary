// @vitest-environment node
import { EditorState, Text } from "@codemirror/state";
import { expect, test } from "vitest";
import { changeOf, separatorOf, textOf } from "./fileText.ts";

const bytesOf = (...parts: (string | number[])[]) =>
  new Uint8Array(
    parts.flatMap((part) =>
      typeof part === "string" ? [...new TextEncoder().encode(part)] : part,
    ),
  ).buffer;

test("reads bytes as text only if they are text in UTF-8", () => {
  expect(textOf(bytesOf("재시도 다섯 번\n"), true)).toBe("재시도 다섯 번\n");
  expect(textOf(bytesOf(""), true)).toBe("");
  // A zero byte is of a file that is no text, and so is a byte that
  // UTF-8 has no place for.
  expect(textOf(bytesOf("PK", [3, 4, 0, 0]), true)).toBeUndefined();
  expect(textOf(bytesOf("caf", [0xe9], "\n"), true)).toBeUndefined();
  // The mark of the byte order stays, to be written back.
  const marked = textOf(bytesOf([0xef, 0xbb, 0xbf], "a\n"), true)!;
  expect(marked).toBe("﻿a\n");
  expect([...new TextEncoder().encode(marked)].slice(0, 3)).toEqual([
    0xef, 0xbb, 0xbf,
  ]);
  // The beginning of a file may end within a character.
  const cut = bytesOf("한글").slice(0, 4);
  expect(textOf(cut, false)).toBe("한");
  expect(textOf(cut, true)).toBeUndefined();
});

test("tells what ends the lines of a text", () => {
  expect(separatorOf("a\nb\n")).toBe("\n");
  expect(separatorOf("a\r\nb\r\n")).toBe("\r\n");
  expect(separatorOf("no end")).toBe("\n");
  // Lines that end in both ways are kept as they are with a line feed:
  // the carriage returns are then characters of their lines.
  expect(separatorOf("a\r\nb\n")).toBe("\n");
});

test("finds the least that turns one text into another", () => {
  expect(changeOf("same", "same")).toBeUndefined();
  expect(changeOf("one\ntwo\n", "one\ntwo\nthree\n")).toEqual({
    from: 8,
    to: 8,
    insert: "three\n",
  });
  expect(changeOf("one\ntwo\nthree\n", "one\nthree\n")).toEqual({
    from: 5,
    to: 9,
    insert: "",
  });
  expect(changeOf("aaa", "aa")).toEqual({ from: 2, to: 3, insert: "" });
  expect(changeOf("", "new")).toEqual({ from: 0, to: 0, insert: "new" });
  for (const [old, now] of [
    ["abcabc", "abc"],
    ["abc", "abcabc"],
    ["a\nb\nc", "a\nB\nc"],
    ["xay", "xaay"],
  ] as const) {
    const { from, to, insert } = changeOf(old, now)!;
    expect(old.slice(0, from) + insert + old.slice(to)).toBe(now);
  }
});

// An editor keeps the lines of a text apart, and joins them again with
// what ended them when the text was read.
test("a text goes through an editor's state with the ends of its lines", () => {
  for (const text of [
    "a\r\nb\r\n",
    "a\nb\n",
    "a\r\nb\n",
    "﻿a\r\n",
    "one line",
  ]) {
    const separator = separatorOf(text);
    const state = EditorState.create({
      doc: Text.of(text.split(separator)),
      extensions: EditorState.lineSeparator.of(separator),
    });
    expect(state.sliceDoc()).toBe(text);
    // What is written in it ends its lines in the same way.
    const written = state.update({
      changes: { from: state.doc.length, insert: Text.of(["", "end"]) },
    }).state;
    expect(written.sliceDoc()).toBe(`${text}${separator}end`);
  }
});
