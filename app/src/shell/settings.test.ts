import { beforeEach, expect, test } from "vitest";
import script from "../../public/theme.js?raw";

// The page names the schemes that it draws in, as index.html does.
const scheme = document.createElement("meta");
scheme.name = "color-scheme";
document.head.append(scheme);

beforeEach(() => {
  localStorage.clear();
  scheme.content = "light dark";
  delete document.documentElement.dataset.theme;
  delete document.documentElement.dataset.font;
});

// Runs what the page runs before the app.
const run = () => void new Function(script)();

test("the page has the chosen theme and typeface before the app runs", () => {
  localStorage.setItem(
    "aviary.settings",
    JSON.stringify({ sidebar: "open", theme: "dark", font: "system" }),
  );
  run();
  expect(document.documentElement.dataset).toMatchObject({
    theme: "dark",
    font: "system",
  });
  expect(scheme.content).toBe("dark");
});

test("the page is as the device has it where nothing is kept", () => {
  run();
  localStorage.setItem("aviary.settings", "not settings");
  run();
  localStorage.setItem("aviary.settings", "null");
  run();
  expect(document.documentElement.dataset.theme).toBeUndefined();
  // The device's theme is no scheme of its own.
  localStorage.setItem("aviary.settings", JSON.stringify({ theme: "system" }));
  run();
  expect(scheme.content).toBe("light dark");
});
