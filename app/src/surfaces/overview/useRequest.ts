import { useQuery } from "@tanstack/react-query";
import { type Approval, type Session, waitingTurn } from "../../client/api.ts";
import { unanswered } from "../../client/turn.ts";
import { useApi } from "../../shell/queries.ts";
import { approvalsQuery } from "../chat/background.ts";
import { requestQuery } from "../chat/queries.ts";

// What a session waits for: exactly the turn that waits, regardless of how
// many messages followed it, or what the session's work asks beside its
// turns. It is read once read is set.
export function useRequest(session: Session, read = true) {
  const api = useApi();
  const inTurn = waitingTurn(session) !== undefined;
  const task = useQuery({
    ...requestQuery(api, session),
    enabled: read && inTurn,
  });
  const beside = useQuery({
    ...approvalsQuery(api, session.id),
    enabled: read && !inTurn,
  });
  const { isPending, isError } = inTurn ? task : beside;
  const turn = task.data;
  const request = turn?.items?.find(
    (item, index): item is Approval =>
      unanswered(item) && !turn.excerpts?.some((ref) => ref.item === index + 1),
  );
  const approval = beside.data?.approvals.find((one) => !one.option_id);
  return {
    isPending,
    isError,
    turn,
    request,
    approval,
    work: beside.data?.work.find((one) => one.id === approval?.work_id),
    call: (request ?? approval)?.tool_call,
  };
}
