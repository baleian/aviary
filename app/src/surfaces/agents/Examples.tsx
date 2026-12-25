import { X } from "lucide-react";
import { Field, TextInput } from "../../ui/Field.tsx";
import { IconButton } from "../../ui/IconButton.tsx";
import styles from "./Examples.module.css";

// How many examples an agent has at most, and how long one is.
const most = 6;
const longest = 500;

// The messages with which a person may begin, a line each. There is always
// an empty line to write the next in, as long as there may be another.
export function Examples({
  value,
  onChange,
}: {
  value: string[];
  onChange: (value: string[]) => void;
}) {
  const lines =
    value.length < most && value.at(-1) !== "" ? [...value, ""] : value;
  return (
    <Field
      name="Examples"
      group
      note="A new chat offers them to begin with, and A2A clients find them on the agent card"
    >
      <ul className={styles.examples}>
        {lines.map((example, at) => (
          // Lines have nothing of their own but their place.
          <li key={at}>
            <TextInput
              aria-label={`Example ${at + 1}`}
              placeholder={
                at === 0 ? "e.g. Review the open pull request" : "Another"
              }
              maxLength={longest}
              value={example}
              onChange={({ currentTarget }) =>
                onChange(lines.with(at, currentTarget.value))
              }
              // Enter goes to the next line. It does not keep the form.
              onKeyDown={(event) => {
                if (event.key !== "Enter" || event.nativeEvent.isComposing)
                  return;
                event.preventDefault();
                event.currentTarget
                  .closest("li")
                  ?.nextElementSibling?.querySelector("input")
                  ?.focus();
              }}
            />
            {example && (
              <IconButton
                label="Remove the example"
                glyph={X}
                onClick={() => onChange(lines.toSpliced(at, 1))}
              />
            )}
          </li>
        ))}
      </ul>
    </Field>
  );
}
