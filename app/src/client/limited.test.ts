// @vitest-environment node
import { expect, test } from "vitest";
import { limited } from "./limited.ts";

test("runs a few at once, and of those that wait the last to come", async () => {
  const few = limited(2);
  const began: string[] = [];
  const ends = new Map<string, () => void>();
  const run = (name: string) =>
    few(async () => {
      began.push(name);
      await new Promise<void>((end) => ends.set(name, end));
      if (name === "c") throw new Error("c broke");
      return name;
    });
  const turn = () => new Promise((resolve) => setTimeout(resolve));
  const end = async (name: string) => {
    ends.get(name)!();
    await turn();
  };
  const all = Promise.allSettled(["a", "b", "c", "d"].map(run));
  await turn();
  expect(began).toEqual(["d", "c"]);
  // One that failed leaves its place too.
  await end("c");
  expect(began).toEqual(["d", "c", "b"]);
  const late = run("e");
  await turn();
  expect(began).toEqual(["d", "c", "b"]);
  await end("d");
  expect(began).toEqual(["d", "c", "b", "e"]);
  await end("b");
  await end("e");
  await end("a");
  expect((await all).map(({ status }) => status)).toEqual([
    "fulfilled",
    "fulfilled",
    "rejected",
    "fulfilled",
  ]);
  expect(await late).toBe("e");
});
