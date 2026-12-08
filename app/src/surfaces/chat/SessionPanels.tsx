import { Workspace } from "../../shell/Workspace.tsx";
import { Conversation } from "./Conversation.tsx";
import { SessionInfo } from "./SessionInfo.tsx";

// A session on the desk: its conversation, and the panels that the person
// opens beside it.
export function SessionPanels() {
  return (
    <Workspace
      main="chat"
      panels={{
        chat: { title: "Conversation", panel: <Conversation /> },
        session: { title: "Session", panel: <SessionInfo />, width: 372 },
      }}
    />
  );
}
