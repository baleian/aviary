import { type ReactNode, useState } from "react";
import type { Platform } from "../platform/platform.ts";
import { readSettings, SettingsContext, writeSettings } from "./settings.ts";

// Gives the settings that the device keeps, and keeps what changes.
export function SettingsProvider({
  platform,
  children,
}: {
  platform: Platform;
  children: ReactNode;
}) {
  const [settings, setSettings] = useState(() => readSettings(platform));
  const change = (changed: Partial<typeof settings>) => {
    const next = { ...settings, ...changed };
    setSettings(next);
    writeSettings(platform, next);
  };
  return (
    <SettingsContext value={[settings, change]}>{children}</SettingsContext>
  );
}
