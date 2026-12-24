import { Select as Base } from "@base-ui/react/select";
import { Check, ChevronDown } from "lucide-react";
import { Icon } from "./Icon.tsx";
import menu from "./menu.module.css";
import styles from "./Select.module.css";

// One of several choices, in a menu that opens under what names the
// chosen one. label names what is chosen, for those who do not see it
// beside the choices. A quiet one is a word of a head or a toolbar, not a
// field of a form.
export function Select<Value extends string>({
  label,
  value,
  choices,
  onChange,
  disabled = false,
  quiet = false,
}: {
  label: string;
  value: Value;
  choices: readonly { value: Value; name: string }[];
  onChange: (value: Value) => void;
  disabled?: boolean;
  quiet?: boolean;
}) {
  return (
    <Base.Root
      items={choices.map(({ value, name }) => ({ value, label: name }))}
      value={value}
      onValueChange={(chosen) => {
        if (chosen !== null) onChange(chosen as Value);
      }}
      disabled={disabled}
    >
      <Base.Trigger
        className={quiet ? styles.quiet : styles.trigger}
        aria-label={label}
      >
        <Base.Value />
        <Base.Icon className={styles.caret}>
          <Icon glyph={ChevronDown} size={14} bold />
        </Base.Icon>
      </Base.Trigger>
      <Base.Portal>
        <Base.Positioner
          sideOffset={6}
          align={quiet ? "end" : "start"}
          alignItemWithTrigger={false}
        >
          <Base.Popup className={`${menu.popup} ${styles.popup}`}>
            {choices.map((choice) => (
              <Base.Item
                key={choice.value}
                value={choice.value}
                className={menu.item}
              >
                <span className={menu.check}>
                  <Base.ItemIndicator>
                    <Icon glyph={Check} />
                  </Base.ItemIndicator>
                </span>
                <Base.ItemText>{choice.name}</Base.ItemText>
              </Base.Item>
            ))}
          </Base.Popup>
        </Base.Positioner>
      </Base.Portal>
    </Base.Root>
  );
}
