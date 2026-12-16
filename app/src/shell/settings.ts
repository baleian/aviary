import { useRouterState } from "@tanstack/react-router";
import { createContext, useContext } from "react";
import type { Platform } from "../platform/platform.ts";

// How the app is set on this device.
export interface Settings {
  // Whether the sidebar shows its names, or is collapsed into a rail.
  sidebar: "open" | "collapsed";
  directory: "cards" | "list";
  // Calendar days of agent workload to show in the overview and directory.
  workload: "today" | "week" | "month";
  // The theme: the device's, or the person's choice over it.
  theme: "system" | "light" | "dark";
  // The typeface: the app's, or the device's.
  font: "pretendard" | "system";
  // Whose sessions the list has, where callers sign in: the person's own,
  // or everyone's.
  sessions: "mine" | "all";
  // How wide what is said in a conversation reads: in a column, or across
  // the whole panel.
  width: "column" | "full";
  // The agents whose sessions the list has, by their IDs, for each space
  // by its name: of all the space's agents where it names none.
  agents: Record<string, string[]>;
  // How the person arranged the panels of a conversation: what is side by
  // side and what is one under another, as in "chat|session,files" and
  // "chat,(terminal|changes)". Empty until they arrange them.
  panels: string;
  // With automatic placement, the saved layout only determines which
  // panels are open. A move pins their positions across window sizes.
  autoPanels: boolean;
  // The sizes of the parts of the arrangement, in pixels: the width of a
  // part of a row, or the height of a part of a column, by the panels in
  // it, as "w:session" and "h:session+files".
  sizes: Record<string, number>;
  // Where the panels that are closed were: each by its name, with the side
  // of its neighbor that it was on and the panels of that neighbor, as
  // "bottom chat".
  closed: Record<string, string>;
  // The sections of a panel that are folded, by their names.
  folded: string[];
}

const defaults: Settings = {
  sidebar: "open",
  directory: "cards",
  workload: "week",
  theme: "system",
  font: "pretendard",
  sessions: "mine",
  width: "column",
  agents: {},
  panels: "",
  autoPanels: true,
  sizes: {},
  closed: {},
  folded: [],
};

// What each setting that is a choice may be.
type Choice =
  | "workload"
  | "directory"
  | "sidebar"
  | "theme"
  | "font"
  | "sessions"
  | "width";
const choices: { [Key in Choice]: readonly Settings[Key][] } = {
  sidebar: ["open", "collapsed"],
  directory: ["cards", "list"],
  workload: ["today", "week", "month"],
  theme: ["system", "light", "dark"],
  font: ["pretendard", "system"],
  sessions: ["mine", "all"],
  width: ["column", "full"],
};

const name = "aviary.settings";

// The settings that the device keeps. What it keeps may be of another
// version of the app, so only what is known is taken from it.
export function readSettings(platform: Platform): Settings {
  let kept: Partial<Record<keyof Settings, unknown>> = {};
  try {
    const parsed: unknown = JSON.parse(platform.settings.read(name) ?? "{}");
    if (typeof parsed === "object" && parsed !== null) kept = parsed;
  } catch {
    // Not settings.
  }
  const setting = <Key extends Choice>(key: Key): Settings[Key] => {
    const known: readonly unknown[] = choices[key];
    return known.includes(kept[key])
      ? (kept[key] as Settings[Key])
      : defaults[key];
  };
  const { agents, panels, sizes, closed, folded } = kept;
  // What the device keeps of the kind, by name.
  const record = <Kind>(
    kept: unknown,
    is: (value: unknown) => value is Kind,
  ): Record<string, Kind> =>
    Object.fromEntries(
      Object.entries(
        typeof kept === "object" && kept !== null ? kept : {},
      ).filter((entry): entry is [string, Kind] => is(entry[1])),
    );
  return {
    sidebar: setting("sidebar"),
    directory: setting("directory"),
    workload: setting("workload"),
    theme: setting("theme"),
    font: setting("font"),
    sessions: setting("sessions"),
    width: setting("width"),
    agents: record(
      agents,
      (ids): ids is string[] =>
        Array.isArray(ids) && ids.every((id) => typeof id === "string"),
    ),
    panels: typeof panels === "string" ? panels : defaults.panels,
    // Keep the positions of layouts saved before automatic placement.
    autoPanels: !panels || kept.autoPanels === true,
    sizes: record(sizes, (size): size is number => Number.isFinite(size)),
    closed: record(closed, (name) => typeof name === "string"),
    folded: Array.isArray(folded)
      ? folded.filter((name) => typeof name === "string")
      : defaults.folded,
  };
}

export function writeSettings(platform: Platform, settings: Settings) {
  platform.settings.write(name, JSON.stringify(settings));
}

export const SettingsContext = createContext<
  [Settings, (changed: Partial<Settings>) => void] | null
>(null);

// The settings, and what changes them.
export function useSettings() {
  const settings = useContext(SettingsContext);
  if (!settings) throw new Error("no settings above this component");
  return settings;
}

// What the window shows: the app, or in its place the settings of the app
// or those of the space of the address.
export function useArea(): "app" | "settings" | "space" {
  return useRouterState({
    select: ({ location: { pathname } }) =>
      pathname.startsWith("/settings")
        ? "settings"
        : /^\/s\/[^/]+\/manage(\/|$)/.test(pathname)
          ? "space"
          : "app",
  });
}
