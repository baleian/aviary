import { Search } from "lucide-react";
import { Icon } from "./Icon.tsx";
import styles from "./Find.module.css";

// What finds one of many: a field for what is sought. label names what it
// finds, for those who do not see the field's icon.
export function Find({
  label,
  value,
  onChange,
}: {
  label: string;
  value: string;
  onChange: (value: string) => void;
}) {
  return (
    <label className={styles.find}>
      <Icon glyph={Search} />
      <input
        aria-label={label}
        placeholder="Find"
        value={value}
        onChange={({ currentTarget }) => onChange(currentTarget.value)}
      />
    </label>
  );
}
