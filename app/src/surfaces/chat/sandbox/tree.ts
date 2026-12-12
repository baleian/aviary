import { File, FileText, Folder, FolderOpen, Image } from "lucide-react";
import { createContext, useContext } from "react";
import { ApiError, type Entry } from "../../../client/api.ts";
import { kindOf } from "../files/kind.ts";

// What is given a name in the tree: an entry that gets another, or a new
// file or directory in the directory.
export type Naming =
  | { rename: string }
  | { directory: string; makes: "file" | "folder" }
  | undefined;

// What the tree of a session's files shares: the session, which of its
// directories are open, what opens and saves an entry, and for those who
// may change the files what names, deletes and uploads.
export interface Tree {
  session: string;
  open: ReadonlySet<string>;
  toggle: (path: string) => void;
  view: (path: string) => void;
  download: (path: string, entry: Entry) => void;
  // The file that is open beside the conversation, by its path.
  current?: string;
  // What is being saved on the device, by its path.
  saving?: string;
  changes: boolean;
  naming: Naming;
  name: (naming: Naming) => void;
  named: (name: string) => Promise<void>;
  remove: (path: string, entry: Entry) => void;
  pick: (directory: string, what: "files" | "folder") => void;
  // The directory that files are dragged over, to be dropped into.
  over?: string;
  // The entry that is dragged to another directory, by its path: drag
  // tells which, and that none is any longer.
  moving?: string;
  drag: (path?: string) => void;
  // The entry that was gone to from what was found, by its path, until
  // its line has come into view: arrived tells that it has.
  reached?: string;
  arrived: () => void;
}

export const TreeContext = createContext<Tree | null>(null);

export function useTree(): Tree {
  const tree = useContext(TreeContext);
  if (!tree) throw new Error("no tree of files above this component");
  return tree;
}

// What an entry of the tree carries while it is dragged to another
// directory, in the place of the files that are dragged from the device.
export const dragged = "application/x-aviary-entry";

// The mark of an entry: a directory, open or not, a picture, a text, or
// another file.
export function glyphOf(entry: Entry, open = false) {
  if (entry.type === "directory") return open ? FolderOpen : Folder;
  const { view } = kindOf(entry.name);
  return view === "image" ? Image : view === "text" ? FileText : File;
}

// Why a directory, or what was found, could not be read.
export function notRead(error: Error): string {
  return error instanceof ApiError && error.code === "no_room"
    ? "No worker has room for the sandbox"
    : `Not read: ${error.message}`;
}
