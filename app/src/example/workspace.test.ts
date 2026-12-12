// @vitest-environment node
import { expect, test } from "vitest";
import { Api, ApiError, type Entry } from "../client/api.ts";
import { exampleFetch } from "./fetch.ts";
import { accessToken } from "./provider.ts";
import { sessions } from "./sessions.ts";

// The API of the example installation, as one who signed in.
const api = new Api("http://example.invalid", (input, init) => {
  const headers = new Headers(init?.headers);
  headers.set("authorization", `Bearer ${accessToken}`);
  return exampleFetch(input, { ...init, headers });
});

const named = (entries: Entry[]) =>
  entries.map((entry) => `${entry.name} ${entry.type}`);

// What the API refuses a request with.
async function refusedWith(asked: Promise<unknown>): Promise<string> {
  const error = await asked.then(
    () => undefined,
    (error: unknown) => error,
  );
  return error instanceof ApiError ? error.code : String(error);
}

test("serves the workspace of a session that has a sandbox", async () => {
  const session = sessions.find(
    (other) => other.sandbox === "asleep" && !other.ended_at,
  )!;
  // The directories first, and each kind by name. A link is as what it
  // names in the workspace.
  const top = await api.entries(session.id, "");
  expect(named(top.entries)).toEqual([
    ".github directory",
    "cmd directory",
    "data directory",
    "docs directory",
    "internal directory",
    "logs directory",
    "scripts directory",
    "testdata directory",
    "webhooks directory",
    ".gitignore file",
    "elsewhere symlink",
    "go.mod file",
    "latest file",
    "Makefile file",
    "missed-events.txt file",
    "README.md file",
  ]);
  expect(session.sandbox).toBe("awake");
  // A directory with more than a page goes on from the next of the page.
  const first = await api.entries(session.id, "testdata/cases");
  expect(first.entries).toHaveLength(200);
  const second = await api.entries(session.id, "testdata/cases", first.next);
  const third = await api.entries(session.id, "testdata/cases", second.next);
  expect(third.next).toBeUndefined();
  expect(
    [...first.entries, ...second.entries, ...third.entries].map(
      (entry) => entry.name,
    ),
  ).toEqual(
    Array.from(
      { length: 460 },
      (_, nth) => `case-${String(nth + 1).padStart(4, "0")}.json`,
    ),
  );

  const found = await api.found(session.id, "SENDER");
  expect(found.entries.map((entry) => entry.path)).toEqual([
    "webhooks/sender.go",
    "webhooks/sender_test.go",
  ]);

  // A file, whole or its beginning, with its version.
  const readme = top.entries.find((entry) => entry.name === "README.md")!;
  const whole = await api.file(session.id, "README.md");
  expect(await whole.bytes.text()).toMatch(/^# payments\n/);
  expect(whole.version).toBe(readme.version);
  const begun = await api.file(session.id, "README.md", 10);
  expect(await begun.bytes.text()).toBe("# payments");
  expect(begun.size).toBe(readme.size);

  // A write replaces the file as it was read, and not one that changed.
  const written = await api.write(
    session.id,
    "README.md",
    new Blob(["# mine\n"]),
    { version: readme.version },
  );
  expect(written.size).toBe(7);
  expect(written.version).not.toBe(readme.version);
  expect(
    await refusedWith(
      api.write(session.id, "README.md", new Blob(["late"]), {
        version: readme.version,
      }),
    ),
  ).toBe("file_changed");
  expect(
    await refusedWith(
      api.write(session.id, "README.md", new Blob(["new"]), { absent: true }),
    ),
  ).toBe("exists");
  expect(
    (
      await api.write(session.id, "notes/todo.md", new Blob(["to do"]), {
        absent: true,
      })
    ).name,
  ).toBe("todo.md");

  // What is written is kept byte for byte.
  const bytes = new Uint8Array([
    0xef, 0xbb, 0xbf, 0x61, 0x0d, 0x0a, 0x00, 0xff,
  ]);
  await api.write(session.id, "notes/bytes.bin", new Blob([bytes]));
  expect(
    new Uint8Array(
      await (await api.file(session.id, "notes/bytes.bin")).bytes.arrayBuffer(),
    ),
  ).toEqual(bytes);
  await api.remove(session.id, "notes/bytes.bin");

  // A directory, a move, and a directory that goes with what it holds.
  expect((await api.makeDirectory(session.id, "drafts/old")).type).toBe(
    "directory",
  );
  expect(
    (await api.move(session.id, "notes/todo.md", "drafts/todo.md")).name,
  ).toBe("todo.md");
  expect(await refusedWith(api.move(session.id, "go.mod", "Makefile"))).toBe(
    "exists",
  );
  await api.remove(session.id, "testdata");
  expect(named((await api.entries(session.id, "drafts")).entries)).toEqual([
    "old directory",
    "todo.md file",
  ]);
  expect(await refusedWith(api.entries(session.id, "testdata"))).toBe(
    "not_found",
  );

  // A directory as a ZIP file.
  const archive = await api.archive(session.id, "webhooks");
  const packed = new Uint8Array(await archive.arrayBuffer());
  expect(new TextDecoder().decode(packed.slice(0, 2))).toBe("PK");
  expect(new TextDecoder().decode(packed)).toContain("webhooks/sender.go");
});

test("refuses the workspace of a session without a sandbox", async () => {
  const ended = sessions.find((other) => other.ended_at)!;
  expect(await refusedWith(api.entries(ended.id, ""))).toBe("session_ended");
});
