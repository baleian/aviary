import { createContext, useContext } from "react";

// A file of a session's workspace that is open to be read and written, by
// its path. unsaved tells that the person wrote in it what is not saved,
// and from which version of the file. source tells of a file that can be
// drawn, as Markdown is, whether it shows as it is written: until the
// person has chosen, one with a text in it is drawn.
export interface OpenFile {
  path: string;
  unsaved?: { from?: string };
  source?: boolean;
}

// The files of the session that shows that are open, in the order in
// which they opened, and what changes them.
export interface OpenFiles {
  files: readonly OpenFile[];
  // The one of them that shows, by its path.
  at?: string;
  // Opens the file at the path, unless it is open, and shows it.
  open: (path: string) => void;
  // Closes the files at the paths: once the person has let go of what
  // they wrote in them and did not save.
  close: (paths: readonly string[]) => void;
  // What the person wrote in the file and has not saved.
  text: (path: string) => string | undefined;
  // Keeps what the person wrote in the file, from the version of it: or
  // with no text, that nothing of it is unsaved.
  write: (path: string, text?: string, from?: string) => void;
  // Shows the file as it is written, or drawn.
  show: (path: string, source: boolean) => void;
  // An open file is at another path once it was moved, itself or a
  // directory above it, and is open no longer once it was deleted.
  moved: (from: string, to: string) => void;
  removed: (path: string) => void;
}

export const OpenFileContext = createContext<OpenFiles | null>(null);

export function useOpenFile(): OpenFiles {
  const files = useContext(OpenFileContext);
  if (!files) throw new Error("no session's panels above this component");
  return files;
}
