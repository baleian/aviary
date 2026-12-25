// @vitest-environment node
import { expect, test } from "vitest";
import type { Api } from "../../../client/api.ts";
import { given } from "./shown.ts";

const reads: unknown[][] = [];
const api = {
  read: async (...asked: unknown[]) => {
    reads.push(asked);
    return { bytes: new Blob(["read"]), size: 9 };
  },
} as unknown as Api;

test("takes a piece of content that has its bytes or its text as a file", async () => {
  // A picture, named by what it is.
  const picture = given(
    api,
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
    api,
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
      api,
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
    given(api, { type: "resource_link", uri: "https://example.com/a.md" }, "a"),
  ).toBeUndefined();
});

test("reads a file that came without its bytes where the API has it", async () => {
  const url = "/v1/sessions/s/work/w/events/3/media/1";
  const picture = given(
    api,
    { type: "image", mimeType: "image/png", size: 9, url },
    "a",
  )!;
  expect(picture).toMatchObject({ key: url, name: "image.png", size: 9 });
  expect(await (await picture.read(4)).bytes.text()).toBe("read");
  expect(reads).toEqual([[url, 4]]);
});

test("calls a file that has no name as the call that got it does", () => {
  const named = (mimeType: string, named: string) =>
    given(api, { type: "image", data: btoa("x"), mimeType }, "a", { named })!;
  expect(named("image/png", "robin.png").name).toBe("robin.png");
  expect(named("image/jpeg", "robin.jpeg").name).toBe("robin.jpeg");
  // The tool sent another format than the file has.
  expect(named("image/jpeg", "robin.v2.png")).toMatchObject({
    name: "robin.v2.jpg",
    kind: { type: "image/jpeg" },
  });
  expect(
    given(
      api,
      { type: "image", data: btoa("x"), uri: "file:///a/jay.png" },
      "a",
      { named: "robin.png" },
    )!.name,
  ).toBe("jay.png");
});
