// @vitest-environment happy-dom
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { AGENT } from "./catalogs.ts";
import { type A2uiMessage, Surface } from "./Surface.tsx";

afterEach(cleanup);

const created = (components: unknown[], dataModel = {}): A2uiMessage => ({
  version: "1.0",
  createSurface: { surfaceId: "s1", catalogId: AGENT, components, dataModel },
});

it("fills in a surface as its messages come", () => {
  const first = [
    created([{ id: "root", component: "Text", text: { "@path": "/left" } }], {
      left: "3 to go",
    }),
  ];
  const { rerender } = render(<Surface id="s1" messages={first} />);
  expect(document.querySelector(".a2-text")!.textContent).toBe("3 to go");
  const next = [
    ...first,
    {
      version: "1.0",
      updateDataModel: { surfaceId: "s1", path: "/left", value: "done" },
    },
  ];
  rerender(<Surface id="s1" messages={next} />);
  expect(document.querySelector(".a2-text")!.textContent).toBe("done");
});

it("loads a picture from another site, and shows one that does not load as missing", () => {
  const url = "https://images.example.com/poster.jpg";
  render(
    <Surface
      id="s1"
      messages={[
        created([
          { id: "root", component: "Image", url, description: "The poster" },
        ]),
      ]}
    />,
  );
  const picture = screen.getByRole("img", { name: "The poster" });
  expect(picture.getAttribute("src")).toBe(url);
  // As when the installation's policy keeps the browser from loading images
  // from other sites.
  fireEvent.error(picture);
  expect(document.querySelector("img")).toBeNull();
  expect(document.querySelector(".a2-unloaded")!.textContent).toBe(
    "The poster",
  );
});

it("shows a chart as a table too", async () => {
  const user = userEvent.setup();
  render(
    <Surface
      id="s1"
      messages={[
        created([
          {
            id: "root",
            component: "Chart",
            kind: "line",
            title: "Cancellations",
            labels: ["Jul", "Aug"],
            series: [
              { name: "Basic", values: [162, 141] },
              { name: "Pro", values: [44, 41] },
            ],
          },
        ]),
      ]}
    />,
  );
  // The series are told apart by their names, not by color alone.
  expect(document.querySelector(".a2-legend")!.textContent).toBe("BasicPro");
  await user.click(
    screen.getByRole("button", { name: "Show the data as a table" }),
  );
  const rows = [...document.querySelectorAll(".a2-table tbody tr")];
  expect(rows.map((row) => row.textContent)).toEqual(["Jul16244", "Aug14141"]);
});

// A button's text is what the person says with it, unless the agent gave the
// action a message of its own.
it("tells what a button says with its action", async () => {
  const user = userEvent.setup();
  const onAction = vi.fn(async () => false);
  const button = (id: string, label: unknown, userMessage?: string) => [
    {
      id,
      component: "Button",
      child: id + "_l",
      action: { event: { name: id, ...(userMessage && { userMessage }) } },
    },
    { id: id + "_l", component: "Text", text: label },
  ];
  render(
    <Surface
      id="s1"
      messages={[
        created(
          [
            {
              id: "root",
              component: "Row",
              children: ["short", "send", "ask"],
            },
            ...button("short", "Make it shorter"),
            ...button("send", { "@path": "/send" }),
            ...button("ask", "Ask", "Ask Kim first"),
          ],
          { send: "Send it" },
        ),
      ]}
      onAction={onAction}
    />,
  );
  for (const label of ["Make it shorter", "Send it", "Ask"]) {
    await user.click(screen.getByRole("button", { name: label }));
  }
  const said = onAction.mock.calls.map(
    (call) => (call as unknown as [{ userMessage?: string }])[0].userMessage,
  );
  expect(said).toEqual(["Make it shorter", "Send it", "Ask Kim first"]);
});

// A table row's button reports its row with the context that the agent gave
// the action, if any, and names the row in the person's message.
it("tells which row of a table a button is on", async () => {
  const user = userEvent.setup();
  const onAction = vi.fn(async () => false);
  const table = (id: string, more: object) => ({
    id,
    component: "Table",
    columns: [{ key: "plan", label: "Plan" }],
    rows: { "@path": "/plans" },
    ...more,
  });
  render(
    <Surface
      id="s1"
      messages={[
        created(
          [
            { id: "root", component: "Column", children: ["bare", "told"] },
            table("bare", { action: { event: { name: "open" } } }),
            table("told", {
              action: {
                event: {
                  name: "show",
                  context: { by: "plan", period: { "@path": "/period" } },
                },
              },
              actionLabel: "Details",
            }),
          ],
          { plans: [{ plan: "Pro" }, { plan: "Enterprise" }], period: "May" },
        ),
      ]}
      onAction={onAction}
    />,
  );
  await user.click(screen.getAllByRole("button", { name: "Open" })[1]);
  await user.click(screen.getAllByRole("button", { name: "Details" })[0]);
  const sent = onAction.mock.calls.map((call) => {
    const [action] = call as unknown as [
      { name: string; context: unknown; userMessage: string },
    ];
    return [action.name, action.context, action.userMessage];
  });
  expect(sent).toEqual([
    ["open", { row: "Enterprise" }, "Open Enterprise"],
    ["show", { row: "Pro", by: "plan", period: "May" }, "Details Pro"],
  ]);
});

it("writes changes and figures as people read them", () => {
  render(
    <Surface
      id="s1"
      messages={[
        created([
          {
            id: "root",
            component: "Column",
            children: ["plans", "conversion", "details"],
          },
          {
            id: "plans",
            component: "Table",
            columns: [
              { key: "plan", label: "Plan" },
              { key: "growth", label: "Growth", kind: "delta" },
              { key: "churn", label: "Churn", kind: "delta", better: "down" },
            ],
            rows: [{ plan: "Pro", growth: 0.128, churn: 0.004 }],
          },
          {
            id: "conversion",
            component: "Stat",
            label: "Conversion",
            value: 0.038,
            format: "percent",
            delta: 0.003,
            deltaFormat: "points",
          },
          {
            id: "details",
            component: "KeyValue",
            items: [{ label: "MRR", value: 24662000 }],
          },
        ]),
      ]}
    />,
  );
  // A change is a fraction, and up is better unless the column says
  // otherwise.
  const changes = [...document.querySelectorAll(".a2-table .a2-delta")];
  expect(changes.map((change) => change.textContent)).toEqual([
    "+12.8%",
    "+0.4%",
  ]);
  expect(changes.map((change) => change.classList.contains("good"))).toEqual([
    true,
    false,
  ]);
  // Points are percentage points of a percent figure.
  expect(document.querySelector(".a2-stat .a2-delta")!.textContent).toContain(
    "0.3 pts",
  );
  expect(document.querySelector(".a2-kv dd")!.textContent).toBe("24,662,000");
});
