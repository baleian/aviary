import { act, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeAll, expect, test, vi } from "vitest";
import { draft, surface } from "../../../example/surfaces.ts";
import { SurfaceCard, type OnAct } from "./SurfaceCard.tsx";

// The renderer of surfaces is read before a test waits for what it draws.
beforeAll(async () => {
  await import("../../../a2ui/Surface.tsx");
}, 60_000);

const mail = draft.find((item) => item.type === "surface")!;

test("only the card waiting for its input closes its open modal", async () => {
  const user = userEvent.setup();
  const editor = surface(
    "editor",
    [
      { id: "root", component: "Modal", trigger: "open", content: "field" },
      { id: "open", component: "Text", text: "Edit name" },
      {
        id: "field",
        component: "TextField",
        label: "Name",
        value: { "@path": "/name" },
      },
    ],
    { name: "Ada" },
  );
  const send = vi.fn<OnAct>();
  const cards = (pending?: "editor" | "mail", locked = false) => (
    <>
      <SurfaceCard
        item={editor}
        over
        agent="analyst"
        pending={pending === "editor"}
        onAct={locked ? undefined : send}
      />
      <SurfaceCard
        item={mail}
        over
        agent="analyst"
        pending={pending === "mail"}
      />
    </>
  );
  const { rerender } = render(cards());
  const trigger = await screen.findByText("Edit name");
  await user.click(trigger);
  const dialog = screen.getByRole("dialog") as HTMLDialogElement;
  expect(dialog.open).toBe(true);
  const field = screen.getByDisplayValue("Ada");
  await user.type(field, " Lovelace");

  rerender(cards("mail"));
  expect(dialog.open).toBe(true);
  rerender(cards(undefined, true));
  expect(field).toHaveProperty("disabled", true);
  expect(dialog.open).toBe(true);
  rerender(cards("editor"));
  expect(dialog.isConnected).toBe(true);
  expect(dialog.open).toBe(false);
  rerender(cards());
  expect(dialog.open).toBe(false);
  await user.click(trigger);
  expect(dialog.open).toBe(true);
  expect(screen.getByDisplayValue("Ada Lovelace")).toBe(field);
});

function card(request: string, onAct: OnAct) {
  return (
    <SurfaceCard
      item={mail}
      target={{ id: mail.id, request }}
      over={false}
      agent="analyst"
      onAct={onAct}
    />
  );
}

test.each(["busy", "refused"])(
  "a new request clears a %s button on the same surface",
  async (state) => {
    const user = userEvent.setup();
    const send = vi.fn<OnAct>();
    if (state === "busy") send.mockResolvedValue(true);
    else send.mockRejectedValue(new Error("Request closed"));
    const { rerender } = render(card("1", send));
    const button = await screen.findByRole("button", { name: "Send" });
    await user.click(button);
    if (state === "busy") expect(button).toHaveProperty("disabled", true);
    else expect(await screen.findByRole("alert")).toBeTruthy();
    rerender(card("2", send));
    expect(screen.queryByRole("alert")).toBeNull();
    expect(button).toHaveProperty("disabled", false);
  },
);

test("a late rejection cannot replace the next request's pending action", async () => {
  const user = userEvent.setup();
  let reject!: (error: Error) => void;
  const first = new Promise<boolean>((_, fail) => {
    reject = fail;
  });
  const send = vi
    .fn<OnAct>()
    .mockReturnValueOnce(first)
    .mockResolvedValue(true);
  const { rerender } = render(card("1", send));
  const button = await screen.findByRole("button", { name: "Send" });
  await user.click(button);
  rerender(card("2", send));
  await user.click(button);
  expect(send).toHaveBeenCalledTimes(2);
  await act(async () => reject(new Error("Request closed")));
  expect(screen.queryByRole("alert")).toBeNull();
  expect(button).toHaveProperty("disabled", true);
});
