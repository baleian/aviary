// @vitest-environment node
import { expect, test } from "vitest";
import type { Api } from "../../../client/api.ts";
import { distinctOf, filesIn, given } from "./shown.ts";

const reads: unknown[][] = [];
const api = {
  read: async (...asked: unknown[]) => {
    reads.push(asked);
    return { bytes: new Blob(["read"]), size: 9 };
  },
} as unknown as Api;

test("takes a piece of content that has its bytes or its text as a file", async () => {
  // A picture, named by what it is.
  const picture = given(api, {
    type: "image",
    data: btoa("not a picture"),
    mimeType: "image/png",
  })!;
  expect(picture).toMatchObject({
    name: "image.png",
    kind: { view: "image", type: "image/png" },
    size: 13,
  });
  expect(await (await picture.read()).bytes.text()).toBe("not a picture");
  // Its beginning alone.
  expect((await picture.read(3)).bytes.size).toBe(3);
  // A file with its text, named by the end of where it is.
  const notes = given(api, {
    type: "resource",
    resource: { uri: "file:///home/notes.md", text: "# Notes" },
  })!;
  expect(notes).toMatchObject({ name: "notes.md", kind: { view: "text" } });
  expect(await (await notes.read()).bytes.text()).toBe("# Notes");
  // A file with its bytes, and a name of its own.
  expect(
    given(api, {
      type: "resource",
      name: "sales.xlsx",
      resource: { uri: "file:///tmp/x", blob: btoa("PK") },
    }),
  ).toMatchObject({ name: "sales.xlsx", size: 2 });
});

test("takes a piece that only says where something is, or is broken, as no file", () => {
  expect(
    given(api, { type: "resource_link", uri: "https://example.com/a.md" }),
  ).toBeUndefined();
  expect(
    given(api, { type: "image", mimeType: "image/png", data: "not base64!" }),
  ).toBeUndefined();
});

test("reads a file that came without its bytes where the API has it", async () => {
  const url = "/v1/sessions/s/work/w/bodies/3?end=12&decode=base64";
  const picture = given(api, {
    type: "image",
    mimeType: "image/png",
    size: 9,
    url,
  })!;
  expect(picture).toMatchObject({ key: url, name: "image.png", size: 9 });
  expect(await (await picture.read(4)).bytes.text()).toBe("read");
  expect(reads).toEqual([[url, 4]]);
});

test("tells the files of a call apart, and those that are the same", () => {
  const image = { type: "image", mimeType: "image/png" };
  const files = filesIn(api, [
    { ...image, data: btoa("one") },
    { type: "text" },
    { ...image, url: "/bodies/1", digest: "a" },
    { ...image, data: btoa("one") },
    { ...image, url: "/bodies/2", digest: "a" },
    // It is not known whether these are the same.
    { ...image, url: "/bodies/3" },
    { ...image, url: "/bodies/4" },
  ]);
  expect(files).toHaveLength(6);
  expect(new Set(files.map(({ key }) => key)).size).toBe(6);
  expect(distinctOf(files)).toEqual([files[0], files[1], files[4], files[5]]);
});

test("calls a file that has no name as the call that got it does", () => {
  const named = (mimeType: string, named: string) =>
    given(api, { type: "image", data: btoa("x"), mimeType }, named)!;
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
      "robin.png",
    )!.name,
  ).toBe("jay.png");
});
