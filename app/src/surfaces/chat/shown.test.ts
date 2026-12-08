// @vitest-environment node
import { expect, test } from "vitest";
import { given } from "./shown.ts";

test("takes a piece of content that has its bytes or its text as a file", async () => {
  // A picture, named by what it is.
  const picture = given(
    { type: "image", data: btoa("not a picture"), mimeType: "image/png" },
    "a",
  )!;
  expect(picture).toMatchObject({
    key: "a",
    name: "image.png",
    kind: { view: "image", type: "image/png" },
    size: 13,
  });
  expect(await (await picture.read()).bytes.text()).toBe("not a picture");
  // Its beginning alone.
  expect((await picture.read(3)).bytes.size).toBe(3);
  // A file with its text, named by the end of where it is.
  const notes = given(
    {
      type: "resource",
      resource: { uri: "file:///home/notes.md", text: "# Notes" },
    },
    "b",
  )!;
  expect(notes).toMatchObject({ name: "notes.md", kind: { view: "text" } });
  expect(await (await notes.read()).bytes.text()).toBe("# Notes");
  // A file with its bytes, and a name of its own.
  expect(
    given(
      {
        type: "resource",
        name: "sales.xlsx",
        resource: { uri: "file:///tmp/x", blob: btoa("PK") },
      },
      "c",
    ),
  ).toMatchObject({ name: "sales.xlsx", size: 2 });
});

test("takes a piece that only says where something is as no file", () => {
  expect(
    given({ type: "resource_link", uri: "https://example.com/a.md" }, "a"),
  ).toBeUndefined();
});
