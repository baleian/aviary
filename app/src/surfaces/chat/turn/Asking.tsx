import { type ComponentProps, useMemo } from "react";
import {
  approvalPath,
  type Approval,
  type Turn,
  type Work,
  type WorkApproval,
} from "../../../client/api.ts";
import { excerptsOf } from "../../../client/bodies.ts";
import { usePast } from "../../../ui/now.ts";
import { nameOf } from "../background.ts";
import { Ask } from "./Ask.tsx";
import { detailNodes, useDetails } from "./useDetails.tsx";

// The request of a turn with the ID, once all of it was read: nobody should
// answer for what does not show. base is where the turn's long values are.
export function AskWhole({
  turn: told,
  base,
  id,
  ...ask
}: { turn: Turn; base: string; id: string } & Omit<
  ComponentProps<typeof Ask>,
  "request"
>) {
  const { turn, fields, incomplete } = useDetails(told, base);
  const request = turn.items?.find(
    (item): item is Approval => item.type === "approval" && item.id === id,
  );
  if (!request) return null;
  if (incomplete.has(request)) return detailNodes(fields.get(request));
  return <Ask request={request} {...ask} />;
}

// A request that no turn waits for, and the work that asks, if the harness
// tells which.
export function Asking({
  session,
  approval,
  work,
  card,
  onAnswer,
}: {
  session: string;
  approval: WorkApproval;
  work?: Work;
  card?: boolean;
  onAnswer?: (approval: string, option: string) => Promise<void>;
}) {
  const late = usePast(approval.answered_at, approval.confirm_by);
  const { id } = approval;
  // It is read as one of a turn that has nothing else.
  const asked = useMemo((): Turn => {
    const { id, tool_call, options, option_id, bodies, asked_at } = approval;
    return {
      id,
      seq: 0,
      state: "running",
      created_at: asked_at,
      message: { messageId: "", role: "ROLE_USER", parts: [] },
      items: [{ type: "approval", id, tool_call, options, option_id }],
      excerpts: excerptsOf(bodies, id, 1),
    };
  }, [approval]);
  return (
    <AskWhole
      // An answer that was not taken in time can be sent again.
      key={String(late)}
      turn={asked}
      base={approvalPath(session, id)}
      id={id}
      from={work && nameOf(work)}
      unconfirmed={late}
      card={card}
      onAnswer={onAnswer && ((option) => onAnswer(id, option))}
    />
  );
}
