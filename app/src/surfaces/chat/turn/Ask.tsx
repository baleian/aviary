import { type ReactNode, useState } from "react";
import type { Approval } from "../../../client/api.ts";
import { Button } from "../../../ui/Button.tsx";
import { Dot } from "../../../ui/Dot.tsx";
import styles from "./Ask.module.css";
import { changeOf, shownBy } from "./change.ts";
import { Diff } from "./Diff.tsx";
import { about, goesByName } from "./tool.ts";

// What the agent's harness asks before it calls a tool, by the kind of
// the tool.
const questions: Record<string, string> = {
  execute: "Run this command?",
  edit: "Change this file?",
  delete: "Delete this file?",
  move: "Move this file?",
  read: "Read this file?",
  fetch: "Fetch this address?",
  search: "Search for this?",
};

// What the tool is given besides what the request shows already. All else
// is shown: the person answers for the whole of it.
function besides(input: unknown, shown: string): unknown {
  if (input == null || input === shown) return undefined;
  if (typeof input !== "object" || Array.isArray(input)) return input;
  const rest = Object.entries(input).filter(([, value]) => value !== shown);
  return rest.length > 0 ? Object.fromEntries(rest) : undefined;
}

// A request of the agent's harness that waits for a person: what it means
// to do, and the answers that it takes. onAnswer answers with one of them,
// for those who may: others see what is asked. from names what asks, if it
// is not the turn around the request. An answer that was sent may not have
// reached the harness once unconfirmed tells so: the same can be sent again.
// card draws the request apart from a conversation.
export function Ask({
  request,
  from,
  unconfirmed = false,
  card = false,
  onAnswer,
}: {
  request: Partial<Omit<Approval, "outcome">>;
  from?: ReactNode;
  unconfirmed?: boolean;
  card?: boolean;
  onAnswer?: (option: string) => Promise<void>;
}) {
  // The answer that is on its way.
  const [answering, setAnswering] = useState<string>();
  const [refused, setRefused] = useState<string>();
  const call = request.tool_call ?? { id: "" };
  const changes = shownBy(call);
  const what = about(call);
  const rest = besides(call.input, what);
  const answer = async (option: string) => {
    setAnswering(option);
    setRefused(undefined);
    try {
      await onAnswer!(option);
    } catch (error) {
      setRefused(error instanceof Error ? error.message : String(error));
      setAnswering(undefined);
    }
  };
  // The first answer that allows is the one that a person most likely means.
  const options = request.options ?? [];
  const likely = options.find((option) => option.kind?.startsWith("allow"));
  const sent = request.option_id;
  return (
    <div
      className={styles.ask}
      role="group"
      aria-label="Waits for an answer"
      data-card={card || undefined}
      data-asks={(onAnswer && !request.option_id) || undefined}
    >
      <p className={styles.question}>
        <Dot state="waiting" silent />
        {(!goesByName(call) && questions[call.kind!]) || "Allow this?"}
        {from && <span className={styles.from}>{from}</span>}
      </p>
      <div className={styles.whole}>
        <pre className={styles.about} data-kind={call.kind}>
          {what}
        </pre>
        {request.tool_call_json ? (
          <pre>{request.tool_call_json}</pre>
        ) : (
          rest !== undefined &&
          (changes.length > 0 ? (
            <details>
              <summary>Request</summary>
              <pre>{JSON.stringify(rest, null, 2)}</pre>
            </details>
          ) : (
            <pre>{JSON.stringify(rest, null, 2)}</pre>
          ))
        )}
        {changes.map(({ content, line }, index) => (
          <div key={index}>
            {content.operation && <pre>{content.path}</pre>}
            <Diff {...changeOf(content, line)} />
          </div>
        ))}
      </div>
      {onAnswer && (
        <div className={styles.options}>
          {options.map((option) => (
            <Button
              key={option.id}
              small={card}
              tone={
                option === likely
                  ? "primary"
                  : option.kind?.startsWith("reject")
                    ? "quiet"
                    : undefined
              }
              disabled={
                !!answering ||
                (sent !== undefined && !(unconfirmed && sent === option.id))
              }
              onClick={() => void answer(option.id)}
            >
              {answering === option.id && <Dot state="running" silent />}
              {option.name ?? option.id}
            </Button>
          ))}
        </div>
      )}
      {unconfirmed && onAnswer && !answering && (
        <p className={styles.note}>
          The answer was not confirmed. You can send it again.
        </p>
      )}
      {refused && <p className={styles.refused}>Not answered: {refused}</p>}
    </div>
  );
}
