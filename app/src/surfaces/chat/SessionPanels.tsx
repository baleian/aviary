import { Workspace } from "../../shell/Workspace.tsx";
import { Changes } from "./Changes.tsx";
import { Conversation } from "./Conversation.tsx";
import { FilesPanel } from "./FilesPanel.tsx";
import { SessionInfo } from "./SessionInfo.tsx";
import { Terminal } from "./Terminal.tsx";

// A session on the desk: its conversation, and the panels that the person
// opens beside it. A wide window has room for the changes too. The
// terminal opens under the conversation, or under the changes in a wide
// window that shows them. The files open under the session's panel, or
// in a column of their own in a wide window.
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
        files: {
          title: "Files",
          panel: <FilesPanel />,
          width: 320,
          under: { usual: "session" },
        },
        session: { title: "Session", panel: <SessionInfo />, width: 372 },
      }}
    />
  );
}
