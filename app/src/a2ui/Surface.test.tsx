import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";
import { show } from "./numbers.ts";
import { type A2uiMessage, Surface } from "./Surface.tsx";
import { CATALOG } from "./shown.ts";

afterEach(() => vi.restoreAllMocks());

test("keeps the rest of a surface while a component cannot be drawn, and draws it once the agent corrects it", async () => {
  // React reports the errors that it catches.
  vi.spyOn(console, "error").mockImplementation(() => {});
  const onAction = vi.fn(() => Promise.resolve(true));
  const drawn: A2uiMessage[] = [
    {
      version: "1.0",
      createSurface: {
        surfaceId: "s",
        catalogId: CATALOG,
        components: [
          { id: "root", component: "Column", children: ["moments", "go"] },
          {
            id: "moments",
            component: "Timeline",
            items: { "@path": "/moments" },
          },
          {
            id: "go",
            component: "Button",
            child: "label",
            action: { event: { name: "go" } },
          },
          { id: "label", component: "Text", text: "Go on" },
        ],
        dataModel: { moments: [null] },
      },
    },
  ];
  const { rerender } = render(
    <Surface id="s" messages={drawn} onAction={onAction} />,
  );
  expect(screen.getByText("Part of this could not be shown")).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "Go on" }));
  await vi.waitFor(() => expect(onAction).toHaveBeenCalledOnce());

  const corrected = {
    version: "1.0",
    updateDataModel: {
      surfaceId: "s",
      path: "/moments",
      value: [{ title: "Launched" }],
    },
  };
  rerender(
    <Surface id="s" messages={[...drawn, corrected]} onAction={onAction} />,
  );
  expect(await screen.findByText("Launched")).toBeTruthy();
  expect(screen.queryByText("Part of this could not be shown")).toBeNull();
});

test("writes a number when an agent gives decimals or a currency that cannot be used", () => {
  expect(show(93, { decimals: 280 })).toBe("93");
  expect(show(0.931, { format: "percent", decimals: -1 })).toBe("93.1%");
  expect(show(28400, { format: "currency", currency: "원" })).toBe("28,400 원");
  expect(show(28400, { format: "currency", currency: "KRW" })).toBe("₩28,400");
});
