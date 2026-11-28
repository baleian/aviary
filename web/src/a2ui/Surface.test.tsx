// @vitest-environment happy-dom
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it } from "vitest";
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
  // The series are told apart by their names, not by their colours alone.
  expect(document.querySelector(".a2-legend")!.textContent).toBe("BasicPro");
  await user.click(
    screen.getByRole("button", { name: "Show the data as a table" }),
  );
  const rows = [...document.querySelectorAll(".a2-table tbody tr")];
  expect(rows.map((row) => row.textContent)).toEqual(["Jul16244", "Aug14141"]);
});
