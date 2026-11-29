import {
  Fragment,
  type InputHTMLAttributes,
  type ReactNode,
  type SelectHTMLAttributes,
  useState,
} from "react";
import { slugify } from "../lib/slug.ts";
import { Icon } from "./Icon.tsx";

// Field is a labeled form control with an optional hint or warning below it.
export function Field({
  label,
  optional,
  hint,
  warning,
  children,
}: {
  label: string;
  // Marks the field as optional, with this text or "optional".
  optional?: boolean | string;
  hint?: ReactNode;
  // A warning about the value that does not block the form.
  warning?: ReactNode;
  children: ReactNode;
}) {
  return (
    <label className="fld">
      <span className="lab">
        {label}
        {optional && <em>{optional === true ? "optional" : optional}</em>}
      </span>
      {children}
      {hint && <span className="hint">{hint}</span>}
      {warning && (
        <span className="hint warn" role="status">
          <Icon name="warn" />
          <span>{warning}</span>
        </span>
      )}
    </label>
  );
}

// Select is a select box of [value, text] options.
export function Select({
  options,
  ...props
}: {
  options: [value: string, text: string][];
} & SelectHTMLAttributes<HTMLSelectElement>) {
  return (
    <span className="sel">
      <select className="inp" {...props}>
        {options.map(([value, text]) => (
          <option key={value} value={value}>
            {text}
          </option>
        ))}
      </select>
      <Icon name="down" />
    </span>
  );
}

// Check is a checkbox with its label.
export function Check({
  children,
  ...props
}: { children?: ReactNode } & InputHTMLAttributes<HTMLInputElement>) {
  return (
    <label className="cb">
      <input type="checkbox" {...props} />
      <i />
      {children && <span>{children}</span>}
    </label>
  );
}

// Options is a radio group of cards. A card's body shows below it while it
// is chosen, and keeps its input while hidden.
export function Options<T extends string>({
  name,
  value,
  onChange,
  choices,
}: {
  name: string;
  value: T;
  onChange: (value: T) => void;
  choices: { value: T; title: string; body?: ReactNode }[];
}) {
  return (
    <div className="opts">
      {choices.map((choice) => (
        <Fragment key={choice.value}>
          <label className="opt">
            <input
              type="radio"
              name={name}
              value={choice.value}
              checked={choice.value === value}
              onChange={() => onChange(choice.value)}
            />
            <span className="dot" />
            <span>
              <b>{choice.title}</b>
            </span>
          </label>
          {choice.body && (
            <div className="opt-body" hidden={choice.value !== value}>
              {choice.body}
            </div>
          )}
        </Fragment>
      ))}
    </div>
  );
}

// Secret is a field for a key or a credential, which the browser neither
// shows nor fills in.
export function Secret(props: InputHTMLAttributes<HTMLInputElement>) {
  return (
    <input
      className="inp mono"
      type="password"
      autoComplete="new-password"
      spellCheck={false}
      {...props}
    />
  );
}

// NameAndSlug renders the "name" and "slug" fields of a project or an agent.
// The slug follows the name until it is edited.
export function NameAndSlug({ example }: { example: string }) {
  const [slug, setSlug] = useState("");
  const [own, setOwn] = useState(false);
  return (
    <div className="fld-row">
      <Field label="Name" optional>
        <input
          className="inp"
          name="name"
          placeholder={example}
          autoComplete="off"
          maxLength={120}
          data-autofocus
          onChange={(event) => {
            if (!own) setSlug(slugify(event.target.value));
          }}
        />
      </Field>
      <Field
        label="Slug"
        hint="Lowercase letters, digits and hyphens. It cannot be changed later."
      >
        <input
          className="inp mono"
          name="slug"
          placeholder={slugify(example)}
          autoComplete="off"
          spellCheck={false}
          maxLength={63}
          value={slug}
          onChange={(event) => {
            setSlug(event.target.value);
            setOwn(event.target.value !== "");
          }}
        />
      </Field>
    </div>
  );
}
