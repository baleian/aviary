import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, test, vi } from "vitest";
import { Api } from "../../../client/api.ts";
import { exampleFetch } from "../../../example/fetch.ts";
import { accessToken } from "../../../example/provider.ts";
import { sessions } from "../../../example/sessions.ts";
import { device, listWhich, listWhose, open } from "../../../testing.tsx";

// No editor draws in a test: a test writes in a field in its place. And
// no PDF is read: one has its pages, with nothing drawn on them.
vi.mock("./editor.ts");
vi.mock("../files/pdf.ts");

// The example installation as its API serves it to the person who is
// signed in, for what a test does there as an agent would.
const there = new Api("http://example.invalid", (input, init) => {
  const headers = new Headers(init?.headers);
  headers.set("authorization", `Bearer ${accessToken}`);
  return exampleFetch(input, { ...init, headers });
});

test("shows the files of a session's sandbox in a tree, opens a file, and saves a file or a directory", async () => {
  const user = userEvent.setup();
  const on = device();
  open("/s/platform/chat/new", { on });
  await user.click(await screen.findByRole("link", { name: /웹훅 발송/ }));
  const session = await screen.findByRole("region", {
    name: "웹훅 발송에 재시도와 백오프 넣기",
  });
  expect(screen.queryByRole("region", { name: "Files" })).toBeNull();
  await user.click(within(session).getByRole("button", { name: "Files" }));
  const files = await screen.findByRole("region", { name: "Files" });
  // It opens under the session's panel.
  expect(JSON.parse(on.settings.read("aviary.settings")!).panels).toBe(
    "chat|session,files",
  );
  // The directory where the agent works: its directories first, and each
  // kind by name.
  await within(files).findByRole("button", { name: "docs" });
  const lines = () =>
    within(files)
      .getAllByRole("button")
      .filter((line) => line.hasAttribute("title"))
      .map((line) => line.textContent);
  expect(lines()).toEqual([
    ".github",
    "cmd",
    "data",
    "docs",
    "internal",
    "logs",
    "scripts",
    "testdata",
    "webhooks",
    ".gitignore",
    "elsewhere",
    "go.mod",
    "latest",
    "Makefile",
    "missed-events.txt",
    "README.md",
  ]);
  // A link that leads out of the workspace opens nothing.
  expect(
    within(files).getByRole<HTMLButtonElement>("button", { name: "elsewhere" })
      .disabled,
  ).toBe(true);

  // A directory opens to what it holds, under it, a page at a time.
  const testdata = within(files).getByRole("button", { name: "testdata" });
  expect(testdata.getAttribute("aria-expanded")).toBe("false");
  await user.click(testdata);
  expect(testdata.getAttribute("aria-expanded")).toBe("true");
  await user.click(await within(files).findByRole("button", { name: "cases" }));
  await within(files).findByRole("button", { name: "case-0001.json" });
  expect(
    within(files).queryByRole("button", { name: "case-0201.json" }),
  ).toBeNull();
  await user.click(within(files).getByRole("button", { name: "Show more" }));
  await within(files).findByRole("button", { name: "case-0201.json" });
  await user.click(testdata);
  expect(
    within(files).queryByRole("button", { name: "case-0001.json" }),
  ).toBeNull();

  // A picture opens beside the conversation, drawn.
  await user.click(within(files).getByRole("button", { name: "docs" }));
  await user.click(
    await within(files).findByRole("button", { name: "latency.svg" }),
  );
  const file = await screen.findByRole("region", { name: "File" });
  const picture = await within(file).findByRole<HTMLImageElement>("img", {
    name: "latency.svg",
  });
  expect(picture.src).toMatch(/^blob:/);
  expect(screen.queryByRole("dialog")).toBeNull();
  // One that is a text shows as it is written too.
  await user.click(within(file).getByRole("button", { name: "Source" }));
  const source = await within(file).findByRole<HTMLTextAreaElement>("textbox", {
    name: "latency.svg",
  });
  expect(source.value).toMatch(/^<svg /);
  expect(within(file).queryByRole("img", { name: "latency.svg" })).toBeNull();
  // What is written in it is drawn before it is saved.
  await user.type(source, "<!-- more -->");
  await user.click(within(file).getByRole("button", { name: "Source" }));
  expect(
    await within(file).findByRole("img", { name: "latency.svg" }),
  ).toBeTruthy();
  expect(
    within(file).getByRole("tab", { name: "latency.svg Edited" }),
  ).toBeTruthy();
  // A PDF opens as its pages.
  await user.click(
    await within(files).findByRole("button", { name: "report.pdf" }),
  );
  await waitFor(() =>
    expect(
      file.querySelectorAll("[class*=body]:not([hidden]) canvas"),
    ).toHaveLength(2),
  );
  expect(within(file).queryByRole("button", { name: "Save" })).toBeNull();

  // A file is saved on the device as it is, and a directory as a ZIP file.
  const saved: string[] = [];
  vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (
    this: HTMLAnchorElement,
  ) {
    saved.push(this.download);
  });
  await user.click(
    within(files).getByRole("button", { name: "More for go.mod" }),
  );
  await user.click(await screen.findByRole("menuitem", { name: "Download" }));
  await waitFor(() => expect(saved).toEqual(["go.mod"]));
  await user.click(
    within(files).getByRole("button", { name: "More for docs" }),
  );
  await user.click(
    await screen.findByRole("menuitem", { name: "Download as ZIP" }),
  );
  await waitFor(() => expect(saved).toEqual(["go.mod", "docs.zip"]));
  await user.click(within(files).getByRole("button", { name: "Download all" }));
  await waitFor(() =>
    expect(saved).toEqual(["go.mod", "docs.zip", "workspace.zip"]),
  );
});
test("opens a file of a session's sandbox beside the conversation, where its text is written and saved", async () => {
  const user = userEvent.setup();
  const on = device();
  open("/s/platform/chat/new", { on });
  await user.click(await screen.findByRole("link", { name: /웹훅 발송/ }));
  const session = await screen.findByRole("region", {
    name: "웹훅 발송에 재시도와 백오프 넣기",
  });
  const { id } = sessions.find(
    (other) => other.title === "웹훅 발송에 재시도와 백오프 넣기",
  )!;
  const textOf = async (path: string) =>
    (await there.file(id, path)).bytes.text();
  await user.click(within(session).getByRole("button", { name: "Files" }));
  const files = await screen.findByRole("region", { name: "Files" });
  const line = (name: string) => within(files).getByRole("button", { name });

  // A file opens under the conversation, with its text.
  await user.click(
    await within(files).findByRole("button", { name: "go.mod" }),
  );
  await screen.findByRole("region", { name: "File" });
  // The panel is another for each file that opens in it.
  const file = () => screen.getByRole("region", { name: "File" });
  expect(JSON.parse(on.settings.read("aviary.settings")!).panels).toBe(
    "chat,file|session,files",
  );
  const written = (name: string) =>
    within(file()).findByRole<HTMLTextAreaElement>("textbox", { name });
  const was = await textOf("go.mod");
  expect((await written("go.mod")).value).toBe(was);
  expect(
    within(file()).getByRole("tab", { name: "go.mod", selected: true }),
  ).toBeTruthy();
  expect(line("go.mod").getAttribute("aria-current")).toBe("true");
  const save = () =>
    within(file()).getByRole<HTMLButtonElement>("button", { name: "Save" });
  expect(save().disabled).toBe(true);

  // What the person writes is saved when they say so.
  await user.type(await written("go.mod"), "require example.com/retry v1.2.0");
  expect(within(file()).getByRole("img", { name: "Edited" })).toBeTruthy();
  expect(await textOf("go.mod")).toBe(was);
  await user.click(save());
  await waitFor(() =>
    expect(within(file()).queryByRole("img", { name: "Edited" })).toBeNull(),
  );
  expect(await textOf("go.mod")).toBe(`${was}require example.com/retry v1.2.0`);
  // And with the keys that save.
  await user.type(await written("go.mod"), "{Enter}");
  await user.keyboard("{Control>}s{/Control}");
  await waitFor(() =>
    expect(within(file()).queryByRole("img", { name: "Edited" })).toBeNull(),
  );
  expect(await textOf("go.mod")).toBe(
    `${was}require example.com/retry v1.2.0\n`,
  );
  // Writing the text back as it was leaves nothing to save.
  await user.type(await written("go.mod"), "x");
  expect(within(file()).getByRole("img", { name: "Edited" })).toBeTruthy();
  await user.type(await written("go.mod"), "{Backspace}");
  expect(within(file()).queryByRole("img", { name: "Edited" })).toBeNull();

  // A file that the agent wrote shows as it is now, once the files are
  // read again.
  const put = (path: string, text: string) =>
    there.write(id, path, new Blob([text]));
  await put("go.mod", "module example.com/payments\n");
  await user.click(within(files).getByRole("button", { name: "Refresh" }));
  await waitFor(async () =>
    expect((await written("go.mod")).value).toBe(
      "module example.com/payments\n",
    ),
  );
  expect(within(file()).queryByRole("img", { name: "Edited" })).toBeNull();
  // They are read again when a turn of the session has ended, too.
  await put("go.mod", "module example.com/billing\n");
  await user.type(
    within(session).getByRole("textbox", { name: /^Message/ }),
    "Rename the module.{Enter}",
  );
  await waitFor(async () =>
    expect((await written("go.mod")).value).toBe(
      "module example.com/billing\n",
    ),
  );

  // A file that changed while the person wrote in it is not written over
  // without a word: they take it as it is now,
  await user.type(await written("go.mod"), "mine");
  await put("go.mod", "theirs\n");
  await user.click(save());
  const changed = await within(file()).findByRole("alert");
  expect(changed.textContent).toContain(
    "The file changed while you were editing",
  );
  expect(await textOf("go.mod")).toBe("theirs\n");
  await user.click(within(changed).getByRole("button", { name: "Reload" }));
  expect((await written("go.mod")).value).toBe("theirs\n");
  expect(within(file()).queryByRole("alert")).toBeNull();
  expect(within(file()).queryByRole("img", { name: "Edited" })).toBeNull();
  // or keep what they wrote.
  await user.type(await written("go.mod"), "mine");
  await put("go.mod", "theirs again\n");
  await user.click(within(files).getByRole("button", { name: "Refresh" }));
  await user.click(
    within(await within(file()).findByRole("alert")).getByRole("button", {
      name: "Overwrite",
    }),
  );
  await waitFor(() =>
    expect(within(file()).queryByRole("img", { name: "Edited" })).toBeNull(),
  );
  expect(within(file()).queryByRole("alert")).toBeNull();
  expect(await textOf("go.mod")).toBe("theirs\nmine");

  // Another file opens in a tab of its own, and the first stays as it was
  // left, with what was written in it.
  await user.type(await written("go.mod"), " and more");
  await user.click(line("Makefile"));
  expect((await written("Makefile")).value).toBe("test:\n\tgo test ./...\n");
  const tab = (name: string | RegExp) =>
    within(file()).getByRole("tab", { name });
  expect(tab("Makefile").getAttribute("aria-selected")).toBe("true");
  expect(tab("go.mod Edited").getAttribute("aria-selected")).toBe("false");
  expect(line("Makefile").getAttribute("aria-current")).toBe("true");
  await user.click(tab("go.mod Edited"));
  expect((await written("go.mod")).value).toBe("theirs\nmine and more");

  // What was written and not saved is not lost without a word: not as the
  // file closes,
  await user.click(
    within(file()).getByRole("button", { name: "Close go.mod" }),
  );
  const asked = await screen.findByRole("alertdialog", {
    name: "Discard your changes?",
  });
  expect(asked.textContent).toContain(
    "What you wrote in “go.mod” is not saved.",
  );
  await user.click(within(asked).getByRole("button", { name: "Cancel" }));
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  expect((await written("go.mod")).value).toBe("theirs\nmine and more");
  // nor as the person leaves the session.
  await user.click(screen.getByRole("link", { name: /Rotate the staging DB/ }));
  await user.click(
    within(
      await screen.findByRole("alertdialog", { name: "Discard your changes?" }),
    ).getByRole("button", { name: "Cancel" }),
  );
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  expect(within(file()).getByRole("img", { name: "Edited" })).toBeTruthy();
  // A file that closes leaves the one after it showing, or else the one
  // before it.
  await user.click(
    within(file()).getByRole("button", { name: "Close go.mod" }),
  );
  await user.click(
    within(
      await screen.findByRole("alertdialog", { name: "Discard your changes?" }),
    ).getByRole("button", { name: "Discard" }),
  );
  expect((await written("Makefile")).value).toBe("test:\n\tgo test ./...\n");
  expect(within(file()).getAllByRole("tab")).toHaveLength(1);
  expect(await textOf("go.mod")).toBe("theirs\nmine");

  // A new file opens to be written.
  await user.click(within(files).getByRole("button", { name: "Add" }));
  await user.click(await screen.findByRole("menuitem", { name: "New file" }));
  await user.type(
    await within(files).findByRole("textbox", { name: "Name of the new file" }),
    "notes.md{Enter}",
  );
  expect((await written("notes.md")).value).toBe("");
  await user.type(await written("notes.md"), "# Notes");
  await user.click(save());
  await waitFor(() =>
    expect(within(file()).queryByRole("img", { name: "Edited" })).toBeNull(),
  );
  expect(await textOf("notes.md")).toBe("# Notes");

  // The open file is followed where it is renamed to, and is open no
  // longer once it is deleted.
  await user.click(
    within(files).getByRole("button", { name: "More for notes.md" }),
  );
  await user.click(await screen.findByRole("menuitem", { name: "Rename" }));
  const name = await within(files).findByRole("textbox", {
    name: "Name of notes.md",
  });
  await user.clear(name);
  await user.type(name, "plan.md{Enter}");
  expect((await written("plan.md")).value).toBe("# Notes");
  await user.click(
    within(files).getByRole("button", { name: "More for plan.md" }),
  );
  await user.click(await screen.findByRole("menuitem", { name: "Delete" }));
  await user.click(
    within(
      await screen.findByRole("alertdialog", { name: "Delete “plan.md”?" }),
    ).getByRole("button", { name: "Delete" }),
  );
  await waitFor(() =>
    expect(within(file()).queryByRole("tab", { name: "plan.md" })).toBeNull(),
  );
  expect(tab("Makefile").getAttribute("aria-selected")).toBe("true");

  // A file that is no text is not shown.
  await user.click(line("data"));
  await user.click(
    await within(files).findByRole("button", { name: "events.parquet" }),
  );
  expect(
    await within(file()).findByText("Not shown: the file is not text"),
  ).toBeTruthy();
  expect(within(file()).queryByRole("button", { name: "Save" })).toBeNull();

  // Open files of the same name are told apart by their directories.
  await user.click(line("README.md"));
  await user.click(line("docs"));
  await user.click(
    (await within(files).findAllByRole("button", { name: "README.md" }))[0]!,
  );
  expect(
    await within(file()).findByRole("heading", { name: "Documents" }),
  ).toBeTruthy();
  // The menu of a tab closes the other files, or all of them.
  expect(
    within(file())
      .getAllByRole("tab")
      .map((each) => each.textContent),
  ).toEqual(["Makefile", "events.parquet", "README.md", "docs/README.md"]);
  await user.pointer({ keys: "[MouseRight]", target: tab("Makefile") });
  await user.click(
    await screen.findByRole("menuitem", { name: "Close others" }),
  );
  await waitFor(() =>
    expect(within(file()).getAllByRole("tab")).toHaveLength(1),
  );
  expect((await written("Makefile")).value).toBe("test:\n\tgo test ./...\n");
  await user.pointer({ keys: "[MouseRight]", target: tab("Makefile") });
  await user.click(await screen.findByRole("menuitem", { name: "Close all" }));
  expect(await within(file()).findByText("No file is open")).toBeTruthy();
  // An empty editor can reopen a closed file browser.
  await user.click(within(files).getByRole("button", { name: "Close" }));
  await user.click(
    await within(file()).findByRole("button", { name: "Browse files" }),
  );
  expect(await screen.findByRole("region", { name: "Files" })).toBeTruthy();
});
test("draws a Markdown file of a session's sandbox, with its pictures and its links, and shows its source to be written", async () => {
  const user = userEvent.setup();
  open("/s/platform/chat/new");
  await user.click(await screen.findByRole("link", { name: /웹훅 발송/ }));
  const session = await screen.findByRole("region", {
    name: "웹훅 발송에 재시도와 백오프 넣기",
  });
  await user.click(within(session).getByRole("button", { name: "Files" }));
  const files = await screen.findByRole("region", { name: "Files" });
  const line = (name: string) => within(files).findByRole("button", { name });
  await user.click(await line("docs"));
  await user.click(await line("architecture.md"));
  await screen.findByRole("region", { name: "File" });
  const file = () => screen.getByRole("region", { name: "File" });

  // The file is drawn: its headings, its table, and no field to write in.
  expect(
    await within(file()).findByRole("heading", { name: "Architecture" }),
  ).toBeTruthy();
  expect(within(file()).getByRole("table")).toBeTruthy();
  expect(within(file()).queryByRole("textbox")).toBeNull();
  // A picture that it names in the workspace is read from there.
  const picture = await within(file()).findByRole<HTMLImageElement>("img", {
    name: "Latency before and after the cache",
  });
  expect(picture.src).toMatch(/^blob:/);
  // A link to elsewhere opens apart from the app.
  expect(
    within(file()).getByRole("link", { name: "Go" }).getAttribute("target"),
  ).toBe("_blank");

  // Its source is written in, and what was written is drawn before it is
  // saved.
  const source = () => within(file()).getByRole("button", { name: "Source" });
  expect(source().getAttribute("aria-pressed")).toBe("false");
  await user.click(source());
  const written = await within(file()).findByRole<HTMLTextAreaElement>(
    "textbox",
    { name: "architecture.md" },
  );
  expect(written.value).toMatch(/^# Architecture\n/);
  await user.type(written, "{Enter}Retries end after five.");
  expect(within(file()).getByRole("img", { name: "Edited" })).toBeTruthy();
  await user.click(source());
  expect(
    await within(file()).findByText("Retries end after five."),
  ).toBeTruthy();
  expect(within(file()).queryByRole("textbox")).toBeNull();
  await user.click(within(file()).getByRole("button", { name: "Save" }));
  await waitFor(() =>
    expect(within(file()).queryByRole("img", { name: "Edited" })).toBeNull(),
  );

  // A link to another file of the workspace opens that file.
  await user.click(within(file()).getByRole("link", { name: "the sender" }));
  expect(
    (
      await within(file()).findByRole<HTMLTextAreaElement>("textbox", {
        name: "sender.go",
      })
    ).value,
  ).toMatch(/^package webhooks/);
});
test("finds the files of a session's sandbox by name, and goes to what was found", async () => {
  const user = userEvent.setup();
  open("/s/platform/chat/new");
  await user.click(await screen.findByRole("link", { name: /웹훅 발송/ }));
  const session = await screen.findByRole("region", {
    name: "웹훅 발송에 재시도와 백오프 넣기",
  });
  await user.click(within(session).getByRole("button", { name: "Files" }));
  const files = await screen.findByRole("region", { name: "Files" });
  await within(files).findByRole("button", { name: "docs" });
  const find = within(files).getByRole<HTMLInputElement>("textbox", {
    name: "Find a file",
  });

  // What has the letters in its name, each with the directory that it is
  // in, in the place of the tree.
  await user.type(find, "SENDER");
  const found = await within(files).findByRole("button", {
    name: /^sender\.go/,
  });
  expect(found.textContent).toBe("sender.gowebhooks");
  expect(
    within(files).getByRole("button", { name: /^sender_test\.go/ }),
  ).toBeTruthy();
  expect(within(files).queryByRole("button", { name: "docs" })).toBeNull();

  // A file that was found opens, and the tree shows where it is once
  // nothing is looked for.
  await user.click(found);
  await within(await screen.findByRole("region", { name: "File" })).findByRole(
    "textbox",
    { name: "sender.go" },
  );
  await user.clear(find);
  expect(
    (
      await within(files).findByRole("button", { name: "sender.go" })
    ).getAttribute("aria-current"),
  ).toBe("true");
  expect(
    within(files)
      .getByRole("button", { name: "webhooks" })
      .getAttribute("aria-expanded"),
  ).toBe("true");

  // Enter goes to the first that was found. A directory shows in the
  // tree, open.
  await user.type(find, "cases");
  await within(files).findByRole("button", { name: /^cases/ });
  await user.keyboard("{Enter}");
  expect(find.value).toBe("");
  await within(files).findByRole("button", { name: "case-0001.json" });

  // Escape leaves what is looked for.
  await user.type(find, "no such thing");
  expect(await within(files).findByText("None found")).toBeTruthy();
  await user.keyboard("{Escape}");
  expect(find.value).toBe("");
  expect(within(files).getByRole("button", { name: "docs" })).toBeTruthy();
});
test("uploads files and folders to a session's sandbox, and makes, renames and deletes what is there", async () => {
  const user = userEvent.setup();
  open("/s/platform/chat/new");
  await user.click(await screen.findByRole("link", { name: /웹훅 발송/ }));
  const session = await screen.findByRole("region", {
    name: "웹훅 발송에 재시도와 백오프 넣기",
  });
  await user.click(within(session).getByRole("button", { name: "Files" }));
  const files = await screen.findByRole("region", { name: "Files" });
  await within(files).findByRole("button", { name: "docs" });
  const line = (name: string) => within(files).queryByRole("button", { name });

  // The files that the person chooses go to the workspace.
  const chosen = within(files).getByLabelText("Files to upload");
  await user.upload(chosen, [
    new File(["one"], "one.txt"),
    new File(["two"], "two.txt"),
  ]);
  await within(files).findByRole("button", { name: "one.txt" });
  expect(line("two.txt")).toBeTruthy();
  // One replaces what is there only once the person has said that it may.
  await user.upload(chosen, [new File(["again"], "one.txt")]);
  const replace = await screen.findByRole("alertdialog", {
    name: "Replace “one.txt”?",
  });
  await user.click(within(replace).getByRole("button", { name: "Replace" }));
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());

  // A folder goes to the directory that it was chosen for, its files at
  // their paths in it.
  const site = [
    ["site/index.html", "<p>hello</p>"],
    ["site/css/main.css", "p {}"],
  ].map(([path, text]) => {
    const file = new File([text!], path!.slice(path!.lastIndexOf("/") + 1));
    Object.defineProperty(file, "webkitRelativePath", { value: path });
    return file;
  });
  await user.click(
    within(files).getByRole("button", { name: "More for docs" }),
  );
  await user.click(
    await screen.findByRole("menuitem", { name: "Upload a folder" }),
  );
  await user.upload(within(files).getByLabelText("Folder to upload"), site);
  await user.click(await within(files).findByRole("button", { name: "site" }));
  await within(files).findByRole("button", { name: "index.html" });
  await within(files).findByRole("button", { name: "css" });

  // A new directory, by the name that the person writes.
  await user.click(within(files).getByRole("button", { name: "Add" }));
  await user.click(await screen.findByRole("menuitem", { name: "New folder" }));
  await user.type(
    await within(files).findByRole("textbox", {
      name: "Name of the new folder",
    }),
    "drafts{Enter}",
  );
  await within(files).findByRole("button", { name: "drafts" });

  // An entry gets another name, unless something has it.
  const rename = async (from: string, to: string) => {
    await user.click(
      within(files).getByRole("button", { name: `More for ${from}` }),
    );
    await user.click(await screen.findByRole("menuitem", { name: "Rename" }));
    const field = await within(files).findByRole("textbox", {
      name: `Name of ${from}`,
    });
    await user.clear(field);
    await user.type(field, `${to}{Enter}`);
  };
  await rename("two.txt", "second.txt");
  await within(files).findByRole("button", { name: "second.txt" });
  expect(line("two.txt")).toBeNull();
  await rename("second.txt", "one.txt");
  expect((await within(files).findByRole("alert")).textContent).toBe(
    "Not renamed: something is at the path already",
  );
  await user.keyboard("{Escape}");
  expect(line("second.txt")).toBeTruthy();

  // An entry is deleted once the person has said so.
  await user.click(
    within(files).getByRole("button", { name: "More for one.txt" }),
  );
  await user.click(await screen.findByRole("menuitem", { name: "Delete" }));
  const sure = await screen.findByRole("alertdialog", {
    name: "Delete “one.txt”?",
  });
  await user.click(within(sure).getByRole("button", { name: "Delete" }));
  await waitFor(() => expect(line("one.txt")).toBeNull());
  expect(line("second.txt")).toBeTruthy();
});

// The example installation as its API serves it to the person who is
// signed in, for what a test does there as an agent would.
test("moves what a session's sandbox has to another directory, as its line is dragged there", async () => {
  const user = userEvent.setup();
  open("/s/platform/chat/new");
  await user.click(
    await screen.findByRole("link", { name: /Rotate the staging DB/ }),
  );
  const session = await screen.findByRole("region", {
    name: "Rotate the staging DB credentials",
  });
  const { id } = sessions.find(
    (other) => other.title === "Rotate the staging DB credentials",
  )!;
  await user.click(within(session).getByRole("button", { name: "Files" }));
  const files = await screen.findByRole("region", { name: "Files" });
  await within(files).findByRole("button", { name: "docs" });
  const line = (name: string) =>
    within(files).getAllByRole("button", { name }).at(-1)!;
  const held = async (path: string) =>
    (await there.entries(id, path)).entries.map((entry) => entry.name);
  // What is dragged tells that it is an entry of the tree, and not files
  // of the device.
  const carried = {
    types: ["application/x-aviary-entry"],
    setData: () => {},
  };
  const drag = (from: HTMLElement, to: HTMLElement) => {
    fireEvent.dragStart(from, { dataTransfer: carried });
    fireEvent.dragOver(to, { dataTransfer: carried });
    fireEvent.drop(to, { dataTransfer: carried });
    fireEvent.dragEnd(from, { dataTransfer: carried });
  };

  // A file goes to the directory that it is dropped on, which opens.
  drag(line("missed-events.txt"), line("docs"));
  await within(files).findByRole("button", { name: "architecture.md" });
  expect(await held("docs")).toContain("missed-events.txt");
  expect(await held("")).not.toContain("missed-events.txt");
  expect(line("missed-events.txt")).toBeTruthy();
  // Dropped on a file, it goes to the directory that the file is in.
  drag(line("go.mod"), line("architecture.md"));
  await waitFor(async () => expect(await held("docs")).toContain("go.mod"));

  // A directory goes with what it holds, as it showed, and a file of it
  // that is open is followed there.
  await user.click(line("webhooks"));
  await user.click(
    await within(files).findByRole("button", { name: "sender.go" }),
  );
  const file = await screen.findByRole("region", { name: "File" });
  await within(file).findByRole("textbox", { name: "sender.go" });
  drag(line("webhooks"), line("internal"));
  await waitFor(async () =>
    expect(await held("internal/webhooks")).toContain("sender.go"),
  );
  expect(await held("")).not.toContain("webhooks");
  await waitFor(() =>
    expect(
      within(file)
        .getByRole("tab", { name: "sender.go" })
        .getAttribute("title"),
    ).toBe("/home/workspace/internal/webhooks/sender.go"),
  );
  expect(
    (
      await within(files).findByRole("button", { name: "sender.go" })
    ).getAttribute("aria-current"),
  ).toBe("true");

  // Nothing goes to where it is, into itself, or under itself.
  drag(line("docs"), line("architecture.md"));
  drag(line("internal"), line("sender.go"));
  drag(line("Makefile"), line("README.md"));
  // What has the name of something that is there stays where it is.
  drag(line("README.md"), line("docs"));
  expect((await within(files).findByRole("alert")).textContent).toBe(
    "Not moved: something is at the path already",
  );
  expect(await held("")).toEqual(
    expect.arrayContaining(["docs", "internal", "Makefile", "README.md"]),
  );
});
test("shows the files of a session to those who may not act in it, without what changes them", async () => {
  const user = userEvent.setup();
  open("/s/platform/chat/new");
  await screen.findByRole("region", { name: "Needs you" });
  await listWhose(user, "All");
  await user.click(
    await screen.findByRole("link", { name: /Review: rate limiter/ }),
  );
  const session = await screen.findByRole("region", {
    name: "Review: rate limiter for the public API",
  });
  await user.click(within(session).getByRole("button", { name: "Files" }));
  const files = await screen.findByRole("region", { name: "Files" });
  await within(files).findByRole("button", { name: "docs" });
  expect(within(files).queryByRole("button", { name: "Add" })).toBeNull();
  await user.click(
    within(files).getByRole("button", { name: "More for docs" }),
  );
  await screen.findByRole("menuitem", { name: "Download as ZIP" });
  expect(
    screen.getAllByRole("menuitem").map((item) => item.textContent),
  ).toEqual(["Download as ZIP", "Copy path"]);
  await user.keyboard("{Escape}");
  // A file opens to be read.
  await user.click(within(files).getByRole("button", { name: "Makefile" }));
  const file = () => screen.getByRole("region", { name: "File" });
  await screen.findByRole("region", { name: "File" });
  const text = await within(file()).findByRole<HTMLTextAreaElement>("textbox", {
    name: "Makefile",
  });
  expect(text.value).toContain("go test");
  expect(text.readOnly).toBe(true);
  expect(within(file()).queryByRole("button", { name: "Save" })).toBeNull();
  // A Markdown file is drawn, and its source is to read too.
  await user.click(within(files).getByRole("button", { name: "README.md" }));
  expect(
    await within(file()).findByRole("heading", { name: "payments" }),
  ).toBeTruthy();
  await user.click(within(file()).getByRole("button", { name: "Source" }));
  expect(
    (
      await within(file()).findByRole<HTMLTextAreaElement>("textbox", {
        name: "README.md",
      })
    ).readOnly,
  ).toBe(true);
});
test("says why a session has no files to show", async () => {
  const user = userEvent.setup();
  open("/s/platform/chat/new");
  // A session that has ended has no sandbox.
  await screen.findByRole("region", { name: "Needs you" });
  await listWhich(user, "Ended");
  await user.click(
    await screen.findByRole("link", { name: /Move the cron jobs/ }),
  );
  const session = await screen.findByRole("region", {
    name: "Move the cron jobs off the old host",
  });
  await user.click(within(session).getByRole("button", { name: "Files" }));
  const files = await screen.findByRole("region", { name: "Files" });
  expect(within(files).getByText("The session has ended")).toBeTruthy();
  expect(within(files).queryByRole("button", { name: "Refresh" })).toBeNull();
});

test("lists and finds files by itself once the server has room", async () => {
  const user = userEvent.setup();
  const refused = new Set<string>();
  open("/s/platform/chat/new", {
    send: async (input, init) => {
      const { pathname } = new URL(String(input));
      const what = /\/workspace(\/search)?$/.exec(pathname)?.[0];
      if (!what || refused.has(what)) return exampleFetch(input, init);
      refused.add(what);
      return Response.json(
        { code: "request_busy", message: "retry later" },
        { status: 429 },
      );
    },
  });
  await user.click(await screen.findByRole("link", { name: /웹훅 발송/ }));
  const chat = await screen.findByRole("region", {
    name: "웹훅 발송에 재시도와 백오프 넣기",
  });
  await user.click(within(chat).getByRole("button", { name: "Files" }));
  const files = within(await screen.findByRole("region", { name: "Files" }));
  await files.findByTitle("README.md", {}, { timeout: 3000 });
  await user.type(
    files.getByRole("textbox", { name: "Find a file" }),
    "case-0201",
  );
  await files.findByRole(
    "button",
    { name: /^case-0201\.json/ },
    { timeout: 3000 },
  );
  expect([...refused]).toEqual(["/workspace", "/workspace/search"]);
});

test("reveals the active file beyond the first page of a folder", async () => {
  const user = userEvent.setup();
  open("/s/platform/chat/new");
  await user.click(await screen.findByRole("link", { name: /웹훅 발송/ }));
  const chat = await screen.findByRole("region", {
    name: "웹훅 발송에 재시도와 백오프 넣기",
  });
  await user.click(within(chat).getByRole("button", { name: "Files" }));
  const files = within(await screen.findByRole("region", { name: "Files" }));
  const find = files.getByRole<HTMLInputElement>("textbox", {
    name: "Find a file",
  });
  const collapse = files.getByRole("button", { name: "Collapse all folders" });
  await user.type(find, "case-0201");
  const match = await files.findByRole("button", { name: /^case-0201\.json/ });
  await user.keyboard("{ArrowDown}");
  expect(document.activeElement).toBe(match);
  await user.keyboard("{Enter}");
  await user.click(files.getByRole("button", { name: "Reveal active file" }));
  expect(find.value).toBe("");
  expect(
    (await files.findByTitle("case-0201.json")).getAttribute("aria-current"),
  ).toBe("true");
  await user.click(collapse);
  expect(files.queryByTitle("case-0201.json")).toBeNull();
});

test("keeps a draft and line wrapping when switching files by keyboard and menu", async () => {
  const user = userEvent.setup();
  open("/s/platform/chat/new");
  await user.click(await screen.findByRole("link", { name: /웹훅 발송/ }));
  const chat = await screen.findByRole("region", {
    name: "웹훅 발송에 재시도와 백오프 넣기",
  });
  await user.click(within(chat).getByRole("button", { name: "Files" }));
  const files = within(await screen.findByRole("region", { name: "Files" }));
  await user.click(await files.findByRole("button", { name: "Makefile" }));
  const file = within(await screen.findByRole("region", { name: "File" }));
  const field = await file.findByRole<HTMLTextAreaElement>("textbox", {
    name: "Makefile",
  });
  await user.click(file.getByRole("button", { name: "Wrap lines" }));
  expect(field.wrap).toBe("soft");
  await user.type(field, "draft");
  expect(file.getByText("Unsaved")).toBeTruthy();
  await user.click(files.getByRole("button", { name: "go.mod" }));
  const other = await file.findByRole("tab", { name: "go.mod" });
  await user.click(other);
  await user.keyboard("{ArrowLeft}");
  expect(
    file.getByRole("tab", { name: "Makefile Edited", selected: true }),
  ).toBeTruthy();
  expect(
    file.getByRole("button", { name: "Wrap lines", pressed: true }),
  ).toBeTruthy();
  expect(field.value).toContain("draft");
  await user.click(file.getByRole("button", { name: "Switch file" }));
  await user.click(await screen.findByRole("menuitem", { name: "go.mod" }));
  expect(other.getAttribute("aria-selected")).toBe("true");
});
