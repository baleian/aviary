import { useState } from "react";
import type { Approval } from "../../../client/api.ts";
import { Button } from "../../../ui/Button.tsx";
import { Dot } from "../../../ui/Dot.tsx";
import styles from "./Ask.module.css";
import { changeOf, shownBy } from "./change.ts";
import { Diff } from "./Diff.tsx";
import { about } from "./tool.ts";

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

// A request of the agent's harness that waits for a person: what it means
// to do, and the answers that it takes. onAnswer answers with one of them,
// for those who may: others see what is asked.
export function Ask({
  request,
  onAnswer,
}: {
  request: Approval;
  onAnswer?: (option: string) => Promise<void>;
}) {
  const [answering, setAnswering] = useState(false);
  const [refused, setRefused] = useState<string>();
  const call = request.tool_call ?? { id: "" };
  const changes = shownBy(call);
  const answer = async (option: string) => {
    setAnswering(true);
    setRefused(undefined);
    try {
      await onAnswer!(option);
    } catch (error) {
      setRefused(error instanceof Error ? error.message : String(error));
      setAnswering(false);
    }
  };
  // The first answer that allows is the one that a person most likely means.
  const options = request.options ?? [];
  const likely = options.find((option) => option.kind?.startsWith("allow"));
  return (
    <div className={styles.ask} role="group" aria-label="Waits for an answer">
      <p className={styles.question}>
        <Dot state="waiting" silent />
        {questions[call.kind ?? ""] ?? "Allow this?"}
      </p>
      <pre>{about(call)}</pre>
      {request.tool_call_json ? (
        <pre>{request.tool_call_json}</pre>
      ) : (
        call.input != null && <pre>{JSON.stringify(call.input, null, 2)}</pre>
      )}
      {changes.map(({ content, line }, index) => (
        <div key={index}>
          {content.operation && <pre>{content.path}</pre>}
          <Diff {...changeOf(content, line)} />
        </div>
      ))}
      {onAnswer && (
        <div className={styles.options}>
          {options.map((option) => (
            <Button
              key={option.id}
              tone={
                option === likely
                  ? "primary"
                  : option.kind?.startsWith("reject")
                    ? "quiet"
                    : undefined
              }
              disabled={answering}
              onClick={() => void answer(option.id)}
            >
              {option.name ?? option.id}
            </Button>
          ))}
        </div>
      )}
      {refused && <p className={styles.refused}>Not answered: {refused}</p>}
    </div>
  );
}
