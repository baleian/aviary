import {
  FileCode2,
  FileDiff,
  FolderTree,
  MessageSquare,
  PanelRight,
  SquareTerminal,
} from "lucide-react";
import type { ReactNode } from "react";
import { Panel } from "../../../shell/Panel.tsx";
import { arranged } from "../../../shell/workspace/layout.ts";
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

// Use the space left by the sidebar. In three columns, the editor and
// changes share the middle column. With room for four, give each its own
// and move the terminal under the changes.
function automatic(width: number, open?: string[]) {
  const wide = width >= 1980;
  const names =
    open ?? (wide ? ["chat", "changes", "session"] : ["chat", "session"]);
  const template =
    wide && names.includes("changes")
      ? "chat|file|changes,terminal|session,files"
      : width >= 1440
        ? "chat,terminal|file,changes|session,files"
        : "chat,terminal,file|changes|session,files";
  return arranged(template, names, "chat");
}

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
      automatic={automatic}
      panels={{
        chat: {
          title: "Conversation",
          panel: chat,
          icon: MessageSquare,
          minWidth: 520,
          minHeight: 400,
        },
        file: {
          title: "File",
          icon: FileCode2,
          minWidth: 400,
          minHeight: 300,
          heightShare: 40,
          panel: file,
          width: 640,
          flexible: true,
        },
        changes: {
          title: "Changes",
          icon: FileDiff,
          minWidth: 380,
          minHeight: 260,
          heightShare: 47,
          panel: changes,
          width: 640,
          flexible: true,
        },
        terminal: {
          title: "Terminal",
          icon: SquareTerminal,
          minWidth: 320,
          minHeight: 220,
          panel: terminal,
          heightShare: 33,
          width: 640,
          flexible: true,
        },
        files: {
          title: "Files",
          icon: FolderTree,
          minHeight: 220,
          panel: files,
          heightShare: 53,
          width: 320,
        },
        session: {
          title: "Session",
          icon: PanelRight,
          minHeight: 220,
          panel: session,
          width: 372,
        },
      }}
    />
  );
}
