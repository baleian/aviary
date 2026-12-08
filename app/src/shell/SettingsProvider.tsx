import { type ReactNode, useLayoutEffect, useState } from "react";
import type { Platform } from "../platform/platform.ts";
import { readSettings, SettingsContext, writeSettings } from "./settings.ts";

// Gives the settings that the device keeps, and keeps what changes. The
// theme and the typeface are set on the document, for its styles to follow.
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
  useLayoutEffect(() => {
    document.documentElement.dataset.theme = settings.theme;
    document.documentElement.dataset.font = settings.font;
  }, [settings.theme, settings.font]);
  return (
    <SettingsContext value={[settings, change]}>{children}</SettingsContext>
  );
}
