import { act, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, test, vi } from "vitest";
import { draft } from "../../../example/surfaces.ts";
import { SurfaceCard, type OnAct } from "./SurfaceCard.tsx";

const mail = draft.find((item) => item.type === "surface")!;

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
