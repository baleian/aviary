import type { ReactNode } from "react";
import { Panel } from "../../../shell/Panel.tsx";
import { Workspace } from "../../../shell/workspace/Workspace.tsx";
import { Conversation } from "../Conversation.tsx";
import { Forking } from "../Forking.tsx";
import { FilePanel } from "../sandbox/FilePanel.tsx";
import { FilesPanel } from "../sandbox/FilesPanel.tsx";
import { OpenFilesOf } from "../sandbox/OpenFiles.tsx";
import { Changes } from "./Changes.tsx";
import { SessionInfo } from "./SessionInfo.tsx";
import { Terminal } from "./Terminal.tsx";

// A session on the desk: its conversation, and the panels that the person
// opens beside it.
export function SessionPanels() {
  return (
    <OpenFilesOf>
      <Desk
        chat={<Conversation />}
        file={<FilePanel />}
        changes={<Changes />}
        terminal={<Terminal />}
        files={<FilesPanel />}
        session={<SessionInfo />}
      />
    </OpenFilesOf>
  );
}

// A fork on the desk while the server makes it, with the panels where the
// fork's will be, which show nothing until the fork takes its place.
export function ForkingPanels() {
  return (
    <Desk
      chat={<Forking />}
      file={
        <Panel title="File" name="file">
          {null}
        </Panel>
      }
      changes={
        <Panel title="Changes" name="changes">
          {null}
        </Panel>
      }
      terminal={
        <Panel title="Terminal" name="terminal">
          {null}
        </Panel>
      }
      files={
        <Panel title="Files" name="files">
          {null}
        </Panel>
      }
      session={
        <Panel title="Session" name="session">
          {null}
        </Panel>
      }
    />
  );
}

// Where a session's panels are on the desk. A wide window has room for the
// changes too. The terminal opens under the conversation, or under the
// changes in a wide window that shows them. The files open under the
// session's panel, and the file that is open of them under the
// conversation, or next to it in a wide window.
function Desk({
  chat,
  file,
  changes,
  terminal,
  files,
  session,
}: Record<
  "chat" | "file" | "changes" | "terminal" | "files" | "session",
  ReactNode
>) {
  return (
    <Workspace
      main="chat"
      usual="chat|session"
      wide="chat|changes|session"
      panels={{
        chat: { title: "Conversation", panel: chat },
        file: {
          title: "File",
          panel: file,
          width: 640,
          beside: true,
          under: { usual: "chat" },
        },
        changes: { title: "Changes", panel: changes, width: 640, beside: true },
        terminal: {
          title: "Terminal",
          panel: terminal,
          width: 640,
          beside: true,
          under: { usual: "chat", wide: "changes" },
        },
        files: {
          title: "Files",
          panel: files,
          width: 320,
          under: { usual: "session", wide: "session" },
        },
        session: { title: "Session", panel: session, width: 372 },
      }}
    />
  );
}
