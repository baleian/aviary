import { Search, X } from "lucide-react";
import { Icon } from "./Icon.tsx";
import styles from "./Find.module.css";

// What finds one of many: a field for what is sought. label names what it
// finds, for those who do not see the field's icon.
export function Find({
  label,
  placeholder,
  value,
  onChange,
}: {
  label: string;
  placeholder: string;
  value: string;
  onChange: (value: string) => void;
}) {
  return (
    <div className={styles.find}>
      <Icon glyph={Search} />
      <input
        aria-label={label}
        placeholder={placeholder}
        onKeyDown={(e) => {
          if (e.key === "Escape") onChange("");
        }}
        value={value}
        onChange={({ currentTarget }) => onChange(currentTarget.value)}
      />
      {value && (
        <button
          type="button"
          aria-label="Clear search"
          onClick={(e) => {
            e.currentTarget.parentElement?.querySelector("input")?.focus();
            onChange("");
          }}
        >
          <Icon glyph={X} size={14} />
        </button>
      )}
    </div>
  );
}
