import { Radio } from "@base-ui/react/radio";
import { RadioGroup } from "@base-ui/react/radio-group";
import { Check } from "lucide-react";
import { Icon } from "../../ui/Icon.tsx";
import styles from "./Appearance.module.css";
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
    <Page
      title="Appearance"
      subtitle="Changes apply immediately and are saved on this device."
    >
      <h2>Theme</h2>
      <RadioGroup
        className={styles.themes}
        aria-label="Theme"
        value={settings.theme}
        onValueChange={(theme) => change({ theme })}
      >
        {themes.map(({ name, value }) => (
          <Radio.Root key={value} value={value} className={styles.theme}>
            <span className={styles.preview} aria-hidden>
              {value !== "dark" && <Preview theme="light" />}
              {value !== "light" && <Preview theme="dark" />}
            </span>
            <span className={styles.title}>
              {name}
              <Radio.Indicator className={styles.check}>
                <Icon glyph={Check} size={13} />
              </Radio.Indicator>
            </span>
          </Radio.Root>
        ))}
      </RadioGroup>
      <h2>Typography</h2>
      <div className={styles.options}>
        <Row name="Font">
          <Segmented
            label="Font"
            value={settings.font}
            choices={fonts}
            onChange={(font) => change({ font })}
          />
        </Row>
        <div className={styles.sample}>
          <strong>Aa</strong>
          <div>
            <b>Aviary Console</b>
            <span>Agent workspace · 에이전트 작업 공간</span>
          </div>
        </div>
      </div>
      <h2>Conversation layout</h2>
      <div className={styles.options}>
        <Row name="Message width">
          <Segmented
            label="Message width"
            value={settings.width}
            choices={[
              { value: "column", name: "Column" },
              { value: "full", name: "Full width" },
            ]}
            onChange={(width) => change({ width })}
          />
        </Row>
      </div>
    </Page>
  );
}
function Preview({ theme }: { theme: "light" | "dark" }) {
  return (
    <span className={styles.mock} data-theme={theme}>
      <span />
      <span>
        <i />
        <i />
        <i />
      </span>
    </span>
  );
}
