import type { Work, WorkApproval } from "../../../client/api.ts";
import { usePast } from "../../../ui/now.ts";
import { nameOf } from "../background.ts";
import { Ask } from "./Ask.tsx";

// A request that no turn waits for, and the work that asks, if the harness
// tells which.
export function Asking({
  approval,
  work,
  card,
  onAnswer,
}: {
  approval: WorkApproval;
  work?: Work;
  card?: boolean;
  onAnswer?: (approval: string, option: string) => Promise<void>;
}) {
  const late = usePast(approval.answered_at, approval.confirm_by);
  return (
    <Ask
      // An answer that was not taken in time can be sent again.
      key={String(late)}
      request={approval}
      from={work && nameOf(work)}
      unconfirmed={late}
      card={card}
      onAnswer={onAnswer && ((option) => onAnswer(approval.id, option))}
    />
  );
}
