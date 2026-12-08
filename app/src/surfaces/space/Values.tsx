import { Plus, X } from "lucide-react";
import type { Agent } from "../../client/api.ts";
import { dayAndTime } from "../chat/when.ts";
import registry from "./Registry.module.css";
import { Button } from "../../ui/Button.tsx";
import { Field, TextInput } from "../../ui/Field.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { IconButton } from "../../ui/IconButton.tsx";
import { Select } from "../../ui/Select.tsx";
import {
  type Filled,
  type FilledHeader,
  type Kind,
  wrongName,
  wrongWith,
} from "./values.ts";
import styles from "./Values.module.css";

// The ways to fill in a key, each with its name. The stored one is a
// choice only for a key that is stored, and a key of the secret store
// only where the space declares a store.
const keyKinds: { value: Kind; name: string }[] = [
  { value: "none", name: "No key" },
  { value: "plain", name: "Plain text" },
  { value: "secret", name: "Secret" },
  { value: "stored", name: "The stored secret, as it is" },
  { value: "key", name: "Key of the secret store" },
  { value: "sender", name: "Token of each turn's sender" },
];

const headerKinds: { value: Kind; name: string }[] = [
  { value: "plain", name: "Plain text" },
  { value: "secret", name: "Secret" },
  { value: "stored", name: "Stored secret" },
  { value: "key", name: "Store key" },
];

// The kinds among which a value is chosen: was is the kind that it had.
function offered(
  kinds: { value: Kind; name: string }[],
  was: Kind | undefined,
  store: boolean,
) {
  return kinds.filter(
    ({ value }) =>
      (value !== "stored" || was === "stored") && (value !== "key" || store),
  );
}

// The text of a value, as the person writes it for its kind.
function Text({
  label,
  value,
  onChange,
  invalid,
}: {
  label: string;
  value: Filled;
  onChange: (text: string) => void;
  invalid: boolean;
}) {
  if (value.kind === "stored") {
    return <TextInput aria-label={label} value="••••••••" readOnly />;
  }
  return (
    <TextInput
      aria-label={label}
      aria-invalid={invalid || undefined}
      // A secret is not shown as it is written, nor kept by the browser.
      type={value.kind === "secret" ? "password" : "text"}
      autoComplete={value.kind === "secret" ? "new-password" : "off"}
      placeholder={value.kind === "key" ? "Key in the secret store" : "Value"}
      value={value.text}
      onChange={({ currentTarget }) => onChange(currentTarget.value)}
    />
  );
}

// The key of an endpoint: how it is kept, and its value or the name of
// its key in the space's secret store. was is how the key was kept, store
// whether the space declares a secret store, and tried whether to say what
// is wrong with it.
export function KeyField({
  value,
  onChange,
  was,
  store,
  tried,
}: {
  value: Filled;
  onChange: (value: Filled) => void;
  was?: Kind;
  store: boolean;
  tried: boolean;
}) {
  const wrong = tried ? wrongWith(value) : undefined;
  const written = !["none", "sender"].includes(value.kind);
  return (
    <Field
      name="Key"
      group
      wrong={wrong}
      note={
        value.kind === "secret"
          ? "A secret is not shown again"
          : value.kind === "sender"
            ? "Requests carry the token of who sent the turn, in place of a key"
            : undefined
      }
    >
      <div className={written ? styles.key : undefined}>
        <Select
          label="How the key is kept"
          value={value.kind}
          choices={offered(keyKinds, was, store)}
          onChange={(kind) => onChange({ kind, text: "" })}
        />
        {written && (
          <Text
            label="Key"
            value={value}
            invalid={wrong !== undefined}
            onChange={(text) => onChange({ ...value, text })}
          />
        )}
      </div>
    </Field>
  );
}

// The headers that every request to an endpoint carries: each with its
// name, how its value is kept, and the value. were are the kinds that the
// headers had, by their names.
export function Headers({
  headers,
  onChange,
  were,
  store,
  tried,
}: {
  headers: FilledHeader[];
  onChange: (headers: FilledHeader[]) => void;
  were: Record<string, Kind>;
  store: boolean;
  tried: boolean;
}) {
  const change = (at: number, changed: Partial<FilledHeader>) =>
    onChange(
      headers.map((header, index) =>
        index === at ? { ...header, ...changed } : header,
      ),
    );
  return (
    <Field name="Headers" group>
      {headers.length > 0 && (
        <ul className={styles.headers}>
          {headers.map((header, at) => {
            const wrong = tried
              ? (wrongName(header.name) ?? wrongWith(header))
              : undefined;
            return (
              // Headers have no names of their own until they are written.
              <li key={at}>
                <TextInput
                  aria-label="Header name"
                  aria-invalid={
                    (tried && wrongName(header.name) !== undefined) || undefined
                  }
                  placeholder="Name"
                  value={header.name}
                  onChange={({ currentTarget }) =>
                    change(at, { name: currentTarget.value.toLowerCase() })
                  }
                />
                <Select
                  label="How the value is kept"
                  value={header.kind}
                  choices={offered(headerKinds, were[header.name], store)}
                  onChange={(kind) => change(at, { kind, text: "" })}
                />
                <Text
                  label="Header value"
                  value={header}
                  invalid={tried && wrongWith(header) !== undefined}
                  onChange={(text) => change(at, { text })}
                />
                <IconButton
                  label="Remove the header"
                  glyph={X}
                  onClick={() =>
                    onChange(headers.filter((_, index) => index !== at))
                  }
                />
                {wrong && (
                  <span className={styles.wrong} role="alert">
                    {wrong}
                  </span>
                )}
              </li>
            );
          })}
        </ul>
      )}
      <div>
        <Button
          tone="quiet"
          onClick={() =>
            onChange([...headers, { name: "", kind: "plain", text: "" }])
          }
        >
          <Icon glyph={Plus} />
          Add a header
        </Button>
      </div>
    </Field>
  );
}

// What there is to know of something that is kept, under its form: the
// agents that use it, its ID, and when it was changed last.
export function Facts({
  users,
  id,
  at,
}: {
  users: Agent[];
  id: string;
  at: string;
}) {
  return (
    <dl className={registry.facts}>
      <dt>Used by</dt>
      <dd>
        {users.length === 0
          ? "No agents"
          : users.map((agent) => agent.name).join(", ")}
      </dd>
      <dt>ID</dt>
      <dd>
        <code>{id}</code>
      </dd>
      <dt>Changed</dt>
      <dd>{dayAndTime(at)}</dd>
    </dl>
  );
}
