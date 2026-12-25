import {
  FileCode2,
  FileDiff,
  FolderTree,
  Activity,
  MessageSquare,
  PanelRight,
  SquareTerminal,
} from "lucide-react";
import { useState } from "react";
import { arranged } from "../../../shell/workspace/layout.ts";
import { Workspace } from "../../../shell/workspace/Workspace.tsx";
import { Conversation } from "../Conversation.tsx";
import { PointedContext } from "../pointed.ts";
import { FilePanel } from "../sandbox/FilePanel.tsx";
import { FilesPanel } from "../sandbox/FilesPanel.tsx";
import { OpenFilesOf } from "../sandbox/OpenFiles.tsx";
import { Background } from "./Background.tsx";
import { Changes } from "./Changes.tsx";
import { SessionInfo } from "./SessionInfo.tsx";
import { Terminal } from "./Terminal.tsx";

// Use the space left by the sidebar. The conversation comes first: others
// are open from the start where they take no room that it reads in. In
// three columns, the editor and changes share the middle column. With room
// for four, give each its own and move the terminal under the changes.
function automatic(width: number, open?: string[]) {
  const wide = width >= 1980;
  const names =
    open ??
    (wide
      ? ["chat", "changes", "session"]
      : width >= 1280 || !width
        ? ["chat", "session"]
        : ["chat"]);
  const template =
    wide && names.includes("changes")
      ? "chat|file|changes,background,terminal|session,files"
      : width >= 1440
        ? "chat,terminal|file,changes,background|session,files"
        : "chat,terminal,file|changes,background|session,files";
  return arranged(template, names, "chat");
}

export function SessionPanels() {
  return (
    <PointedContext value={useState()}>
      <OpenFilesOf>
        <Workspace
          main="chat"
          automatic={automatic}
          panels={{
            chat: {
              title: "Conversation",
              panel: <Conversation />,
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
              panel: <FilePanel />,
              width: 640,
              flexible: true,
            },
            changes: {
              title: "Changes",
              icon: FileDiff,
              minWidth: 380,
              minHeight: 260,
              heightShare: 47,
              panel: <Changes />,
              width: 640,
              flexible: true,
            },
            background: {
              title: "Background",
              icon: Activity,
              minWidth: 320,
              minHeight: 240,
              heightShare: 40,
              panel: <Background />,
              width: 640,
              flexible: true,
            },
            terminal: {
              title: "Terminal",
              icon: SquareTerminal,
              minWidth: 320,
              minHeight: 220,
              panel: <Terminal />,
              heightShare: 33,
              width: 640,
              flexible: true,
            },
            files: {
              title: "Files",
              icon: FolderTree,
              minHeight: 220,
              panel: <FilesPanel />,
              heightShare: 53,
              width: 320,
            },
            session: {
              title: "Session",
              icon: PanelRight,
              minHeight: 220,
              panel: <SessionInfo />,
              width: 372,
            },
          }}
        />
      </OpenFilesOf>
    </PointedContext>
  );
}
