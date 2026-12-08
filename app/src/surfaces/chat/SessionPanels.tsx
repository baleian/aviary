import { Workspace } from "../../shell/Workspace.tsx";
import { Changes } from "./Changes.tsx";
import { Conversation } from "./Conversation.tsx";
import { SessionInfo } from "./SessionInfo.tsx";

// A session on the desk: its conversation, and the panels that the person
// opens beside it. A wide window has room for the changes too.
export function SessionPanels() {
  return (
    <Workspace
      main="chat"
      usual="chat|session"
      wide="chat|changes|session"
      panels={{
        chat: { title: "Conversation", panel: <Conversation /> },
        changes: {
          title: "Changes",
          panel: <Changes />,
          width: 640,
          beside: true,
        },
        session: { title: "Session", panel: <SessionInfo />, width: 372 },
      }}
    />
  );
}
