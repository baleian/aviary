import { useParams } from "@tanstack/react-router";
import { FileCode2, Files } from "lucide-react";
import { Panel } from "../../../shell/Panel.tsx";
import { usePanel } from "../../../shell/workspace/arrangement.ts";
import { Button } from "../../../ui/Button.tsx";
import { Icon } from "../../../ui/Icon.tsx";
import styles from "./FilePanel.module.css";
import { Opened } from "./Opened.tsx";
import { useOpenFile } from "./openFiles.ts";
import { Tabs } from "./Tabs.tsx";

// The files of the session's sandbox that are open, beside the
// conversation, each in a tab: the text of the one that shows, to read, and
// for those who may act in the session to write and save. A picture and a
// PDF are drawn, and so is a Markdown file with a text in it, until the
// person asks for it as it is written. A file that has changed, as when
// the agent wrote it, shows as it is now: unless the person has written in
// it, who then chooses which of the two stays. A file that is neither a
// text nor drawn is not shown here.
export function FilePanel() {
  const { session } = useParams({ from: "/window/s/$space/chat/$session" });
  const { files, at } = useOpenFile();
  const [browsing, browse] = usePanel("files");
  return (
    <Panel
      name="file"
      title="File"
      glyph={FileCode2}
      heading={files.length > 0 && <Tabs />}
      flat
    >
      {files.length === 0 && (
        <div className={styles.empty}>
          <Icon glyph={Files} size={22} />
          <span>No file is open</span>
          {!browsing && <Button onClick={browse}>Browse files</Button>}
        </div>
      )}
      {/* A file that does not show stays as the person left it. */}
      {files.map((file) => (
        <Opened
          key={`${session}:${file.path}`}
          session={session}
          file={file}
          shows={file.path === at}
        />
      ))}
    </Panel>
  );
}
