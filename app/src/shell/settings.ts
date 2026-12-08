import { createContext, useContext } from "react";
import type { Platform } from "../platform/platform.ts";

// How the app is set on this device.
export interface Settings {
  // Whether the sidebar shows its names, or is collapsed into a rail.
  sidebar: "open" | "collapsed";
}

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
  return { sidebar: kept.sidebar === "collapsed" ? "collapsed" : "open" };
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
