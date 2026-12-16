import {
  File,
  FileCode2,
  FileJson,
  FileText,
  Folder,
  FolderOpen,
  Image,
  Link2,
  Sheet,
  SquareTerminal,
} from "lucide-react";
import type { Entry } from "../../../client/api.ts";
import { Icon } from "../../../ui/Icon.tsx";
import { kindOf } from "../files/kind.ts";
import styles from "./Tree.module.css";

// Keep the same cues in directories, search results and open tabs.
function mark(name: string, type: Entry["type"], open: boolean) {
  if (type === "directory")
    return [open ? FolderOpen : Folder, styles.folder] as const;
  if (type === "symlink") return [Link2, styles.link] as const;
  const { view, ext } = kindOf(name);
  if (view === "image") return [Image, styles.media] as const;
  if (["csv", "tsv"].includes(ext)) return [Sheet, styles.media] as const;
  if (["json", "yaml", "yml", "toml", "jsonl", "ini", "conf"].includes(ext))
    return [FileJson, styles.config] as const;
  if (["sh", "bash", "zsh"].includes(ext) || name === "Makefile")
    return [SquareTerminal, styles.media] as const;
  if (["md", "markdown", "txt", "log", "pdf"].includes(ext))
    return [FileText, styles.doc] as const;
  if (view === "text" || name === "go.mod")
    return [FileCode2, styles.code] as const;
  return [File, styles.link] as const;
}
export function FileMark({
  name,
  type = "file",
  open = false,
}: {
  name: string;
  type?: Entry["type"];
  open?: boolean;
}) {
  const [glyph, tone] = mark(name, type, open);
  return (
    <span aria-hidden className={`${styles.mark} ${tone}`}>
      <Icon glyph={glyph} />
    </span>
  );
}
