// @vitest-environment node
import { expect, test } from "vitest";
import { kindOf, split } from "./files.ts";

test("tells what a file is by its name, or else by its media type", () => {
  expect(kindOf("Sky.PNG")).toEqual({
    ext: "png",
    view: "image",
    type: "image/png",
  });
  expect(kindOf("notes.md")).toEqual({ ext: "md", view: "text" });
  expect(kindOf("Report.PDF")).toEqual({ ext: "pdf", view: "pdf" });
  expect(kindOf("scan", "application/pdf").view).toBe("pdf");
  // The name tells, whatever type the file came with.
  expect(kindOf("sales.csv", "application/vnd.ms-excel").view).toBe("text");
  // A name that tells nothing.
  expect(kindOf("pasted", "image/jpeg; q=1")).toEqual({
    ext: "",
    view: "image",
    type: "image/jpeg",
  });
  expect(kindOf("LICENSE", "text/plain").view).toBe("text");
  expect(kindOf("old.zip", "application/zip")).toEqual({ ext: "zip" });
  expect(kindOf(".env")).toEqual({ ext: "" });
});

test("cuts a long name before its end, which tells names that begin alike apart", () => {
  expect(split("quarterly sales report (2).pdf")).toEqual([
    "quarterly sales report ",
    "(2).pdf",
  ]);
  // A short name is whole.
  expect(split("notes.md")).toEqual(["notes.md", ""]);
  expect(split("a name without an extension")).toEqual([
    "a name without an extens",
    "ion",
  ]);
});
