import { Workspace } from "../../../shell/workspace/Workspace.tsx";
import { Conversation } from "../Conversation.tsx";
import { Changes } from "./Changes.tsx";
import { SessionInfo } from "./SessionInfo.tsx";
import { Terminal } from "./Terminal.tsx";

// A session on the desk: its conversation, and the panels that the person
// opens beside it. A wide window has room for the changes too. The
// terminal opens under the conversation, or under the changes in a wide
// window that shows them.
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
        terminal: {
          title: "Terminal",
          panel: <Terminal />,
          width: 640,
          beside: true,
          under: { usual: "chat", wide: "changes" },
        },
        session: { title: "Session", panel: <SessionInfo />, width: 372 },
      }}
    />
  );
}
