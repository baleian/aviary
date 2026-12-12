import { Radio } from "@base-ui/react/radio";
import { RadioGroup } from "@base-ui/react/radio-group";
import styles from "./Segmented.module.css";

// One of a few choices, side by side. label names what is chosen, for
// those who do not see it beside the choices. A small one goes in a line
// of a list.
export function Segmented<Value extends string>({
  label,
  value,
  choices,
  onChange,
  small = false,
}: {
  label: string;
  value: Value;
  choices: readonly { value: Value; name: string }[];
  onChange: (value: Value) => void;
  small?: boolean;
}) {
  return (
    <RadioGroup
      className={
        small ? `${styles.segmented} ${styles.small}` : styles.segmented
      }
      aria-label={label}
      value={value}
      onValueChange={(chosen) => onChange(chosen as Value)}
    >
      {choices.map((choice) => (
        <Radio.Root
          key={choice.value}
          value={choice.value}
          className={styles.choice}
          data-name={choice.name}
        >
          {choice.name}
        </Radio.Root>
      ))}
    </RadioGroup>
  );
}
