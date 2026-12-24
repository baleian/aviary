import { render } from "@testing-library/react";
import { expect, test } from "vitest";
import type { Line } from "./change.ts";
import { Diff } from "./Diff.tsx";
import styles from "./Diff.module.css";

const drawn = (lines: Line[]) => {
  const { container } = render(<Diff parts={[{ at: 1, lines }]} split />);
  return container.getElementsByClassName(styles.row!).length;
};
const line = (sign: Line["sign"], number: number): Line => ({
  sign,
  number,
  text: `line ${number}`,
});

test("draws a file that is new or gone in one column, and another beside what it was", () => {
  expect(drawn([line("+", 1), line("+", 2), line("\\", 2)])).toBe(0);
  expect(drawn([line("-", 1), line("-", 2)])).toBe(0);
  expect(drawn([line("-", 1), line("+", 1)])).toBe(1);
  expect(drawn([line(" ", 1), line("+", 2)])).toBe(2);
});
