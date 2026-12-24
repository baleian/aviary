import { type ReactNode, useEffect, useLayoutEffect, useState } from "react";
import type { Platform } from "../platform/platform.ts";
import {
  name,
  readSettings,
  SettingsContext,
  writeSettings,
} from "./settings.ts";

// Gives the settings that the device keeps, and keeps what changes. The
// looks that the person chose are set on the document, for its styles to
// follow.
export function SettingsProvider({
  platform,
  children,
}: {
  platform: Platform;
  children: ReactNode;
}) {
  const [settings, setSettings] = useState(() => readSettings(platform));
  const change = (changed: Partial<typeof settings>) => {
    setSettings((now) => ({ ...now, ...changed }));
    // Another tab may have changed the others since this one read them.
    writeSettings(platform, { ...readSettings(platform), ...changed });
  };
  // What is pinned in one tab is pinned in all of them. How a tab looks
  // changes only in that tab.
  useEffect(() => {
    const follow = (event: StorageEvent) => {
      if (event.key !== name) return;
      const { pinned } = readSettings(platform);
      setSettings((now) => ({ ...now, pinned }));
    };
    addEventListener("storage", follow);
    return () => removeEventListener("storage", follow);
  }, [platform]);
  useLayoutEffect(() => {
    const { theme, air, font, size } = settings;
    Object.assign(document.documentElement.dataset, { theme, air, font, size });
  }, [settings]);
  return (
    <SettingsContext value={[settings, change]}>{children}</SettingsContext>
  );
}
