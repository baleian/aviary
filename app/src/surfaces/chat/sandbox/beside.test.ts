// @vitest-environment node
import { expect, test } from "vitest";
import { beside } from "./beside.ts";

test("names the path in the workspace that an address in a file leads to", () => {
  expect(beside("docs/notes.md", "latency.svg")).toBe("docs/latency.svg");
  expect(beside("docs/notes.md", "./img/a.png")).toBe("docs/img/a.png");
  expect(beside("docs/notes.md", "../webhooks/sender.go")).toBe(
    "webhooks/sender.go",
  );
  expect(beside("README.md", "docs/architecture.md#webhooks")).toBe(
    "docs/architecture.md",
  );
  expect(beside("docs/guide/a.md", "/README.md")).toBe("README.md");
  // What an address has in place of a character is that character.
  expect(
    beside("docs/notes.md", "%ED%95%9C%EA%B8%80%20%EB%A9%94%EB%AA%A8.md"),
  ).toBe("docs/한글 메모.md");
  expect(beside("docs/notes.md", "100%.md")).toBe("docs/100%.md");
});

test("names nothing for an address that is not of the workspace", () => {
  for (const address of [
    "https://example.com/a.png",
    "//example.com/a.png",
    "mailto:ada@example.com",
    "data:image/png;base64,AAAA",
    "javascript:alert(1)",
    "#webhooks",
    "",
    "?raw=1",
    // Out of the workspace.
    "../../etc/hosts",
    "../..",
    "/..",
  ]) {
    expect(beside("docs/notes.md", address), address).toBeUndefined();
  }
  // The top of the workspace is no file.
  expect(beside("docs/notes.md", "..")).toBeUndefined();
  expect(beside("README.md", ".")).toBeUndefined();
});
