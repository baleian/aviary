import { Link, useMatch } from "react-router";
import { controls, type ProjectContext } from "../api/project.ts";
import { useMe } from "../api/queries.ts";
import type { Session } from "../api/types.ts";
import { label } from "../lib/format.ts";
import { toast } from "../ui/toast.ts";

// Approval requests already seen, which are not announced again.
const announced = new Set<string>();

// How long a notification shows, in ms.
const SHOWN = 9000;

// useAnnounce returns a function that notifies the caller, anywhere in the
// project, when a turn waits for an approval that the caller may give. Call
// it with each project session that changes. Requests in the session in view
// show in its conversation instead.
export function useAnnounce(
  context: ProjectContext | undefined,
): (session: Session) => void {
  const me = useMe().data;
  const viewed = useMatch("/p/:project/agents/:agent/s/:sid")?.params.sid;
  return (session) => {
    const turn = session.last_turn;
    if (!context || !me || !turn) return;
    const fresh = (turn.approvals ?? [])
      .map((request) => `${turn.id}/${request.id}`)
      .filter((request) => !announced.has(request));
    for (const request of fresh) announced.add(request);
    const agent = context.agents.find((each) => each.id === session.agent_id);
    if (!fresh.length || !agent || viewed === session.id) return;
    if (!controls(context, me, turn)) return;
    toast(
      <>
        <b>{label(agent)}</b> is waiting for you
      </>,
      "",
      SHOWN,
      <Link
        to={`/p/${context.project.slug}/agents/${agent.slug}/s/${session.id}`}
      >
        Review
      </Link>,
    );
  };
}
