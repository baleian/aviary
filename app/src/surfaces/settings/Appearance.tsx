import { Radio } from "@base-ui/react/radio";
import { RadioGroup } from "@base-ui/react/radio-group";
import type { ReactNode } from "react";
import styles from "./Appearance.module.css";
import { type Settings, useSettings } from "../../shell/settings.ts";
import { Segmented } from "../../ui/Segmented.tsx";
import { Group, Row } from "../../shell/Page.tsx";
import { SettingsPage } from "./SettingsPage.tsx";

const themes = [
  { value: "system", name: "System" },
  { value: "light", name: "Light" },
  { value: "dark", name: "Dark" },
] as const;

const airs = [
  { value: "paper", name: "Paper" },
  { value: "night", name: "Night" },
  { value: "sky", name: "Sky" },
] as const;

const sizes = [
  { value: "small", name: "Small" },
  { value: "medium", name: "Medium" },
  { value: "large", name: "Large" },
] as const;

const fonts = [
  { value: "pretendard", name: "Pretendard" },
  { value: "system", name: "System" },
] as const;

// How the app looks on this device.
export function Appearance() {
  const [settings, change] = useSettings();
  const { theme, air } = settings;
  return (
    <SettingsPage name="Appearance">
      <Group title="Theme" note="System follows this device.">
        <Looks
          label="Theme"
          value={theme}
          choices={themes}
          onChange={(theme) => change({ theme })}
          preview={(of) => (
            <>
              {of !== "dark" && <Preview theme="light" air={air} />}
              {of !== "light" && <Preview theme="dark" air={air} />}
            </>
          )}
        />
      </Group>
      <Group title="Backdrop" note="What the window is set in.">
        <Looks
          label="Backdrop"
          value={air}
          choices={airs}
          onChange={(air) => change({ air })}
          preview={(of) => <Preview theme={theme} air={of} />}
        />
      </Group>
      <Group title="Text">
        <Row name="Size">
          <Segmented
            label="Text size"
            value={settings.size}
            choices={sizes}
            onChange={(size) => change({ size })}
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
        <Row name="Messages" note="How wide a conversation reads">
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
      </Group>
    </SettingsPage>
  );
}

// Choices of how the app looks, each shown.
function Looks<Value extends string>({
  label,
  value,
  choices,
  onChange,
  preview,
}: {
  label: string;
  value: Value;
  choices: readonly { value: Value; name: string }[];
  onChange: (value: Value) => void;
  preview: (value: Value) => ReactNode;
}) {
  return (
    <RadioGroup
      className={styles.looks}
      aria-label={label}
      value={value}
      onValueChange={onChange}
    >
      {choices.map(({ value, name }) => (
        <Radio.Root key={value} value={value} className={styles.look}>
          <span className={styles.preview} aria-hidden>
            {preview(value)}
          </span>
          {name}
        </Radio.Root>
      ))}
    </RadioGroup>
  );
}

// The window of the app, in small: its rail, its sessions, and beside them a
// conversation on a sheet.
function Preview({ theme, air }: Pick<Settings, "theme" | "air">) {
  return (
    <span className={styles.mock} data-theme={theme} data-air={air}>
      <span data-theme={air === "night" ? "dark" : theme}>
        <b />
        <i />
        <i />
        <i />
      </span>
      <span>
        <b />
        <i />
        <i />
        <i />
        <i />
      </span>
      <span>
        <i />
        <i />
        <i />
        <b />
      </span>
    </span>
  );
}
