// @vitest-environment happy-dom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { api } from "../../api/client.ts";
import type { Attachment } from "../../api/types.ts";
import { thumbnail } from "../../lib/thumbnail.ts";
import { Carried } from "./Files.tsx";

// The test DOM draws nothing, so a thumbnail is the file's text, which the
// mocked download sets to the file's name.
vi.mock("../../lib/thumbnail.ts", () => ({
  thumbnail: vi.fn(async (file: Blob) => "data:," + (await file.text())),
}));

// The stubbed IntersectionObserver's callbacks, one for each observed card.
let watching: (() => void)[] = [];
// near reports every observed card as near the viewport.
const near = () => watching.splice(0).forEach((tell) => tell());

beforeEach(() => {
  watching = [];
  vi.stubGlobal(
    "IntersectionObserver",
    class {
      tell: IntersectionObserverCallback;
      constructor(tell: IntersectionObserverCallback) {
        this.tell = tell;
      }
      observe() {
        watching.push(() =>
          this.tell(
            [{ isIntersecting: true } as IntersectionObserverEntry],
            this as unknown as IntersectionObserver,
          ),
        );
      }
      disconnect() {}
    },
  );
  vi.spyOn(api, "download").mockImplementation((path) =>
    Promise.resolve(new Blob([path.split("/").pop()!])),
  );
});

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  vi.mocked(thumbnail).mockClear();
});

const file = (name: string, media_type: string, size = 1024): Attachment => ({
  id: name,
  name,
  media_type,
  size,
});

const FILES = [
  file("notes.txt", "text/plain"),
  file("board.xlsx", "application/octet-stream"),
  file("image.png", "image/png"),
  file("design.pdf", "application/pdf"),
  // Too large to be read for a thumbnail.
  file("poster.png", "image/png", (16 << 20) + 1),
];

function show(files: Attachment[], kept = true, client = new QueryClient()) {
  render(
    <QueryClientProvider client={client}>
      <Carried files={files} kept={kept} />
    </QueryClientProvider>,
  );
  const cards = [...document.querySelectorAll<HTMLElement>(".files .file")];
  return { client, cards };
}

// pictures returns each card's thumbnail, or null.
const pictures = () =>
  [...document.querySelectorAll(".files .file")].map(
    (card) => card.querySelector("img")?.getAttribute("src") ?? null,
  );

it("draws a picture of the files that have one, once they are near, and reads no file twice for it", async () => {
  const { client } = show(FILES);
  // Until then each tile shows the file's type.
  expect(
    [...document.querySelectorAll(".files .tile")].map((tile) => [
      tile.className,
      tile.textContent,
    ]),
  ).toEqual([
    ["tile text", "txt"],
    ["tile sheet", "xlsx"],
    ["tile image", "png"],
    ["tile pdf", "pdf"],
    ["tile image", "png"],
  ]);
  expect(api.download).not.toHaveBeenCalled();

  near();
  await vi.waitFor(() =>
    expect(pictures()).toEqual([
      null,
      null,
      "data:,image.png",
      "data:,design.pdf",
      null,
    ]),
  );
  // Only the images and PDFs were read, except the one that is too large.
  expect(vi.mocked(api.download).mock.calls).toEqual([
    ["/v1/attachments/image.png", undefined],
    ["/v1/attachments/design.pdf", undefined],
  ]);
  expect(vi.mocked(thumbnail).mock.calls[1][1]).toEqual({
    ext: "pdf",
    family: "pdf",
    view: "pdf",
  });
  cleanup();

  // What was drawn once is not read again.
  show(FILES, true, client);
  expect(pictures()[2]).toBe("data:,image.png");
  near();
  expect(api.download).toHaveBeenCalledTimes(2);
});

it("keeps the tile of a file that could not be drawn or read", async () => {
  vi.mocked(thumbnail).mockResolvedValueOnce(null);
  vi.mocked(api.download)
    .mockResolvedValueOnce(new Blob(["not a picture"]))
    .mockRejectedValueOnce(new Error("no such resource"));
  show(FILES);
  near();
  await vi.waitFor(() => expect(api.download).toHaveBeenCalledTimes(2));
  await new Promise((resolve) => setTimeout(resolve, 0));
  expect(pictures()).toEqual([null, null, null, null, null]);
  // Neither is tried again.
  expect(api.download).toHaveBeenCalledTimes(2);
});

it("does not read the files of a session that has ended, which are kept no longer", () => {
  const { cards } = show(FILES, false);
  near();
  expect(api.download).not.toHaveBeenCalled();
  expect(document.querySelector(".files button")).toBeNull();
  expect(cards[2].querySelector(".what")!.textContent).toBe("image.png1 KB");
});

it("opens a file that the web UI can show, among those of its message that it can", async () => {
  const user = userEvent.setup();
  const { cards } = show(FILES);
  // A file that cannot be shown can only be downloaded.
  expect(within(cards[1]).queryByRole("button", { name: /^Open/ })).toBeNull();
  expect(
    within(cards[1]).getByRole("button", { name: "Download board.xlsx" }),
  ).toBeTruthy();
  expect(screen.queryByRole("dialog")).toBeNull();

  await user.click(screen.getByRole("button", { name: "Open image.png" }));
  const viewer = screen.getByRole("dialog", { name: "image.png" });
  // The second of the four that can be shown.
  expect(viewer.querySelector(".vw-n")!.textContent).toBe("2 / 4");
  await user.click(within(viewer).getByRole("button", { name: "Next" }));
  expect(screen.getByRole("dialog", { name: "design.pdf" })).toBeTruthy();
  await user.click(
    within(screen.getByRole("dialog")).getByRole("button", { name: "Close" }),
  );
  expect(screen.queryByRole("dialog")).toBeNull();
});
