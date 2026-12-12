import { useRouterState } from "@tanstack/react-router";
import { createContext, useContext } from "react";
import type { Platform } from "../platform/platform.ts";

// How the app is set on this device.
export interface Settings {
  // Whether the sidebar shows its names, or is collapsed into a rail.
  sidebar: "open" | "collapsed";
  // The theme: the device's, or the person's choice over it.
  theme: "system" | "light" | "dark";
  // The typeface: the app's, or the device's.
  font: "pretendard" | "system";
}

const defaults: Settings = {
  sidebar: "open",
  theme: "system",
  font: "pretendard",
};

// What each setting that is a choice may be.
type Choice = "sidebar" | "theme" | "font";
const choices: { [Key in Choice]: readonly Settings[Key][] } = {
  sidebar: ["open", "collapsed"],
  theme: ["system", "light", "dark"],
  font: ["pretendard", "system"],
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
  return {
    sidebar: setting("sidebar"),
    theme: setting("theme"),
    font: setting("font"),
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
