// @vitest-environment happy-dom
import { screen, within } from "@testing-library/react";
import { afterEach, beforeAll, expect, it, vi } from "vitest";
import { api } from "../../api/client.ts";
import { fast, leave, open, titled } from "../../testing.tsx";

beforeAll(fast);
afterEach(leave);

const box = (name: string) =>
  screen.getByRole("checkbox", { name }) as HTMLInputElement;

// may returns what the named member of the project on screen may do.
async function may(name: string) {
  const cell = await screen.findByText(name, { selector: ".who b" });
  return cell.closest("tr")!.querySelector(".can")!.textContent;
}

it("opens the administration from the switcher, and goes back to a project", async () => {
  const user = open("/p/storefront", "alice");
  await user.click(await screen.findByRole("button", { name: /Storefront/ }));
  await user.click(screen.getByRole("menuitem", { name: "Administration" }));

  expect(await screen.findByRole("heading", { name: "Roles" })).toBeTruthy();
  await titled("Roles · Administration · Aviary");
  const tabs = screen.getByRole("navigation", { name: "Administration" });
  expect(within(tabs).getByRole("link", { name: "Roles" }).className).toBe(
    "on",
  );
  expect(screen.queryByRole("navigation", { name: "Project" })).toBeNull();

  await user.click(screen.getByRole("button", { name: "Administration" }));
  expect(
    screen.getByRole("menuitem", { name: "Administration" }).className,
  ).toContain("on");
  await user.click(screen.getByRole("menuitem", { name: /Storefront/ }));
  expect(
    await screen.findByRole("navigation", { name: "Project" }),
  ).toBeTruthy();
  expect(screen.getByRole("button", { name: /Storefront/ })).toBeTruthy();
});

it("changes what the roles allow, all together", async () => {
  const user = open("/admin/roles", "alice");
  const save = await screen.findByRole("button", { name: "Save changes" });
  const discard = screen.getByRole("button", { name: "Discard" });
  expect((save as HTMLButtonElement).disabled).toBe(true);
  expect(box("viewer: See the project").disabled).toBe(true);

  await user.click(box("viewer: Run sessions"));
  expect(screen.getByText("1 unsaved change")).toBeTruthy();
  expect(box("viewer: Run sessions").closest("td")!.className).toBe("chg");
  await user.click(discard);
  expect(box("viewer: Run sessions").checked).toBe(false);
  expect(screen.queryByText(/unsaved/)).toBeNull();

  // Controlling every session includes seeing every session, which counts as
  // a change too.
  await user.click(box("editor: Control every session"));
  expect(box("editor: See every session").checked).toBe(true);
  expect(box("editor: See every session").disabled).toBe(true);
  await user.click(box("viewer: Run sessions"));
  expect(screen.getByText("3 unsaved changes")).toBeTruthy();
  const put = vi.spyOn(api, "put");
  await user.click(save);
  expect(await screen.findByText("Roles saved")).toBeTruthy();
  // Only the roles that changed are sent.
  expect(put.mock.calls.map(([path]) => path)).toEqual([
    "/v1/roles/editor",
    "/v1/roles/viewer",
  ]);
  put.mockRestore();
  expect(screen.queryByText(/unsaved/)).toBeNull();
  expect(screen.getByText(/^Last changed/).textContent).toMatch(
    /by Alice Kim$/,
  );
  expect(box("viewer: Run sessions").checked).toBe(true);
  expect(box("viewer: Run sessions").closest("td")!.className).toBe("");

  // The roles' members in every project may now do what the roles allow.
  await user.click(screen.getByRole("button", { name: "Administration" }));
  await user.click(screen.getByRole("menuitem", { name: /Storefront/ }));
  await user.click(await screen.findByRole("link", { name: "Members" }));
  expect(await may("team-a")).toBe("See the project · run sessions");
  // An editor who also controls every session may do everything.
  expect(await may("dana@example.com")).toBe("Everything in this project");
});

it("is offered only to administrators", async () => {
  const user = open("/p/storefront", "bob");
  await user.click(await screen.findByRole("button", { name: /Storefront/ }));
  expect(screen.getByRole("menuitem", { name: "All projects" })).toBeTruthy();
  expect(screen.queryByRole("menuitem", { name: "Administration" })).toBeNull();
});

it("is not found by others", async () => {
  open("/admin/roles", "bob");
  expect(
    await screen.findByRole("heading", { name: "Not found" }),
  ).toBeTruthy();
  expect(
    screen.queryByRole("navigation", { name: "Administration" }),
  ).toBeNull();
  expect(screen.getByRole("button", { name: "Choose a project" })).toBeTruthy();
});
