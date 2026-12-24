import { expect, test } from "vitest";
import { type Call, about, inShort } from "./tool.ts";

const edit = (path: string): Call => ({
  id: "1",
  kind: "edit",
  title: "Edit",
  locations: [{ path }],
});

test("tells a file of the workspace by its path there, and any other as it is", () => {
  expect(inShort(edit("/home/workspace/src/app.ts"))).toBe("Edit src/app.ts");
  expect(inShort(edit("./src/app.ts"))).toBe("Edit src/app.ts");
  expect(inShort(edit("/etc/hosts"))).toBe("Edit /etc/hosts");
  // What a person allows is told whole.
  expect(about(edit("/home/workspace/src/app.ts"))).toBe(
    "/home/workspace/src/app.ts",
  );
  // A command is no path.
  expect(
    inShort({ id: "1", kind: "execute", input: { command: "./build.sh" } }),
  ).toBe("Run ./build.sh");
});
