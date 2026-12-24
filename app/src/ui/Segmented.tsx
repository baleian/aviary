import { Radio } from "@base-ui/react/radio";
import { RadioGroup } from "@base-ui/react/radio-group";
import styles from "./Segmented.module.css";

// One of a few choices, side by side. label names what is chosen, for
// those who do not see it beside the choices. A small one goes in a line
// of a list. A plain one has no ground of its own, for more choices than a
// few, each with how many it has if that is known.
export function Segmented<Value extends string>({
  label,
  value,
  choices,
  onChange,
  small = false,
  plain = false,
}: {
  label: string;
  value: Value;
  choices: readonly { value: Value; name: string; count?: number }[];
  onChange: (value: Value) => void;
  small?: boolean;
  plain?: boolean;
}) {
  return (
    <RadioGroup
      className={`${plain ? styles.plain : styles.segmented} ${small ? styles.small : ""}`}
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
          {!!choice.count && (
            <span className={styles.count}>
              {choice.count.toLocaleString("en-US")}
            </span>
          )}
        </Radio.Root>
      ))}
    </RadioGroup>
  );
}
