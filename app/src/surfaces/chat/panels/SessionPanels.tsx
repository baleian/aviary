import { Workspace } from "../../../shell/workspace/Workspace.tsx";
import { Conversation } from "../Conversation.tsx";
import { FilePanel } from "../sandbox/FilePanel.tsx";
import { FilesPanel } from "../sandbox/FilesPanel.tsx";
import { OpenFilesOf } from "../sandbox/OpenFiles.tsx";
import { Changes } from "./Changes.tsx";
import { SessionInfo } from "./SessionInfo.tsx";
import { Terminal } from "./Terminal.tsx";

// A session on the desk: its conversation, and the panels that the person
// opens beside it. A wide window has room for the changes too. The
// terminal opens under the conversation, or under the changes in a wide
// window that shows them. The files open under the session's panel, and
// the file that is open of them under the conversation, or next to it in
// a wide window.
export function SessionPanels() {
  return (
    <OpenFilesOf>
      <Workspace
        main="chat"
        usual="chat|session"
        wide="chat|changes|session"
        panels={{
          chat: { title: "Conversation", panel: <Conversation /> },
          file: {
            title: "File",
            panel: <FilePanel />,
            width: 640,
            beside: true,
            under: { usual: "chat" },
          },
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
            under: { usual: "session", wide: "session" },
          },
          session: { title: "Session", panel: <SessionInfo />, width: 372 },
        }}
      />
    </OpenFilesOf>
  );
}
