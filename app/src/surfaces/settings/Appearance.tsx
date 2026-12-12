import { useSettings } from "../../shell/settings.ts";
import { Segmented } from "../../ui/Segmented.tsx";
import { Page, Row } from "../../shell/Page.tsx";

const themes = [
  { value: "system", name: "System" },
  { value: "light", name: "Light" },
  { value: "dark", name: "Dark" },
] as const;

const fonts = [
  { value: "pretendard", name: "Pretendard" },
  { value: "system", name: "System" },
] as const;

// How the app looks on this device.
export function Appearance() {
  const [settings, change] = useSettings();
  return (
    <Page title="Appearance">
      <Row name="Theme">
        <Segmented
          label="Theme"
          value={settings.theme}
          choices={themes}
          onChange={(theme) => change({ theme })}
        />
      </Row>
      <Row name="Font">
        <Segmented
          label="Font"
          value={settings.font}
          choices={fonts}
          onChange={(font) => change({ font })}
        />
      </Row>
    </Page>
  );
}
