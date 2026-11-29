import { cls } from "../lib/cls.ts";
import { Icon } from "../ui/Icon.tsx";

// Small parts that the catalogs' components share.

// Unloaded stands in for an image, a video or audio that is not loaded.
export function Unloaded({ text, size }: { text?: string; size?: string }) {
  return (
    <div className={cls("a2-unloaded", size)}>
      <Icon name="image" className="lg" />
      {text && <span>{text}</span>}
    </div>
  );
}

// Errors shows an input's first validation error, once the input has been
// changed or left.
export function Errors({
  shown,
  errors,
}: {
  shown: boolean;
  errors?: string[];
}) {
  if (!shown || !errors?.length) return null;
  return (
    <span className="hint warn" role="alert">
      <Icon name="warn" />
      <span>{errors[0]}</span>
    </span>
  );
}

// How an approval request was answered: the option, and by whom. A line
// shown alone also names the tool that the request was about.
export interface Answered {
  option?: string;
  allowed?: boolean;
  by?: string;
  tool?: string;
  server?: string;
}

export function AnswerLine({
  answer,
  alone,
}: {
  answer: Answered;
  alone?: boolean;
}) {
  if (!answer.option) {
    return (
      <p className={cls("answer no", alone && "alone")}>
        <Icon name="shield" />
        <span>Not answered</span>
      </p>
    );
  }
  return (
    <p className={cls("answer", !answer.allowed && "no", alone && "alone")}>
      <Icon name="shield" />
      <span>
        {alone && answer.tool && (
          <>
            <b>{answer.tool}</b>
            {answer.server && <> on {answer.server}</>}:{" "}
          </>
        )}
        <b>{answer.option}</b>
        {answer.by && <> by {answer.by}</>}
      </span>
    </p>
  );
}

// Command shows a command that a tool runs. Without a kind it is part of a
// step, and shows where the command runs.
export function Command({
  input,
  kind,
  exit,
}: {
  input: Record<string, unknown>;
  kind?: string;
  // The command's exit code, if it is to be shown.
  exit?: number | null;
}) {
  return (
    <div className={cls("cmd", !kind && "in")}>
      <i>$</i>
      <span>
        {String(input.command)}
        {!kind && typeof input.cwd === "string" && (
          <small>in {input.cwd}</small>
        )}
      </span>
      {kind && <span className="tag">{kind}</span>}
      {exit != null && (
        <span className={cls("tag", exit !== 0 && "bad")}>exit {exit}</span>
      )}
    </div>
  );
}
