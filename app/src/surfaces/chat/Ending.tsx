import { useQueryClient } from "@tanstack/react-query";
import { useNavigate, useParams } from "@tanstack/react-router";
import type { Session } from "../../client/api.ts";
import { useApi, useMe } from "../../shell/queries.ts";
import { Confirm } from "../../ui/Confirm.tsx";
import { sessionTitle } from "../overview/counts.ts";
import { dropSession, keepSession } from "./queries.ts";

// Ends a session, or deletes what is kept of one that has ended, once the
// person has said that they mean it. The question names the session where
// it is asked among others. The window leaves a session that it shows
// before what was read of it goes.
export function Ending({
  space,
  session,
  to,
  named = false,
  open,
  onClose,
}: {
  space: string;
  session?: Session;
  to: "end" | "delete";
  named?: boolean;
  open: boolean;
  onClose: () => void;
}) {
  const api = useApi();
  const me = useMe();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const shown = useParams({ strict: false }).session;
  const running = session?.background?.running ?? 0;
  const which =
    named && session ? `“${sessionTitle(session)}”` : "this session";
  return (
    <Confirm
      open={open}
      onClose={onClose}
      title={`${to === "end" ? "End" : "Delete"} ${which}?`}
      action={to === "end" ? "End session" : "Delete"}
      failed={to === "end" ? "Not ended" : "Not deleted"}
      onConfirm={async () => {
        if (!session) return;
        if (to === "end") {
          keepSession(queryClient, space, me, await api.end(session.id));
          return;
        }
        await api.deleteRecord(session.id);
        if (shown === session.id) {
          await navigate({ to: "/s/$space/chat/new", params: { space } });
        }
        dropSession(queryClient, session.id);
      }}
    >
      {to === "end"
        ? `This deletes its sandbox and workspace files${
            running > 0
              ? `, and stops ${running === 1 ? "the task" : `the ${running} tasks`} in the background`
              : ""
          }. You can still read the conversation.`
        : "This permanently deletes its messages and attachments."}
    </Confirm>
  );
}
