import styles from "../turn/TurnView.module.css";
import type { Lost, Shown } from "./shown.ts";

// An agent can get a file twice, such as a picture that it then reads.
const same = ({ name, size }: Lost) => `${size} ${name}`;

// What is said of the files that the server had no room to keep, each once,
// and not of those that are shown.
export function NotKept({
  files,
  shown = [],
  className = "",
}: {
  files: Lost[];
  shown?: Shown[];
  className?: string;
}) {
  const names = new Map(files.map((file) => [same(file), file.name]));
  for (const file of shown) names.delete(same(file));
  const [first, ...more] = names.values();
  if (!first) return null;
  return (
    <p className={`${styles.state} ${className}`}>
      {more.length === 0
        ? `There was no room to keep ${first}. Ask the agent for it again.`
        : `There was no room to keep ${first} and ${more.length} more. Ask the agent for them again.`}
    </p>
  );
}
