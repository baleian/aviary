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
  // Whose sessions the list has, where callers sign in: the person's own,
  // or everyone's.
  sessions: "mine" | "all";
}

const defaults: Settings = {
  sidebar: "open",
  theme: "system",
  font: "pretendard",
  sessions: "mine",
};

// What each setting may be.
const choices: { [Key in keyof Settings]: readonly Settings[Key][] } = {
  sidebar: ["open", "collapsed"],
  theme: ["system", "light", "dark"],
  font: ["pretendard", "system"],
  sessions: ["mine", "all"],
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
  const setting = <Key extends keyof Settings>(key: Key): Settings[Key] => {
    const known: readonly unknown[] = choices[key];
    return known.includes(kept[key])
      ? (kept[key] as Settings[Key])
      : defaults[key];
  };
  return {
    sidebar: setting("sidebar"),
    theme: setting("theme"),
    font: setting("font"),
    sessions: setting("sessions"),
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

// Whether the window shows the settings, in place of a space.
export function useInSettings(): boolean {
  return useRouterState({
    select: (state) => state.location.pathname.startsWith("/settings"),
  });
}
