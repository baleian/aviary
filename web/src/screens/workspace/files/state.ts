import { useSyncExternalStore } from "react";
import type { Entry } from "../../../api/types.ts";

// Shown is the view of a session's files: the open directories in the tree,
// the open files, and the one in view. It lasts as long as the page, so that
// a session shows again as it was left.
export interface Shown {
  // The paths of the open directories. The workspace itself is always open.
  open: ReadonlySet<string>;
  // The paths of the open files, in tab order.
  tabs: readonly string[];
  // The tab in view.
  at?: string;
  // The files shown as source instead of rendered.
  source: ReadonlySet<string>;
}

const NOTHING: Shown = { open: new Set(), tabs: [], source: new Set() };

const shown = new Map<string, Shown>();
const listeners = new Set<() => void>();

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

function change(session: string, how: (was: Shown) => Shown) {
  shown.set(session, how(shown.get(session) ?? NOTHING));
  for (const listener of listeners) listener();
}

// forget clears the view of every session's files.
export function forget() {
  shown.clear();
  for (const listener of listeners) listener();
}

// useShown returns the view of the session's files.
export function useShown(session: string): Shown {
  return useSyncExternalStore(subscribe, () => shown.get(session) ?? NOTHING);
}

// parentOf returns the path of the directory that holds the path.
export function parentOf(path: string): string {
  const slash = path.lastIndexOf("/");
  return slash < 0 ? "" : path.slice(0, slash);
}

// nameOf returns the last element of the path.
export function nameOf(path: string): string {
  return path.slice(path.lastIndexOf("/") + 1);
}

// join returns the path of a name in a directory.
export function join(directory: string, name: string): string {
  return directory ? directory + "/" + name : name;
}

// above returns the paths of the directories above the path, outermost
// first.
export function above(path: string): string[] {
  const names = path.split("/").slice(0, -1);
  return names.map((_, index) => names.slice(0, index + 1).join("/"));
}

// beside resolves an address in a file, such as "../charts/a.png", to a
// workspace path. It returns undefined if the address points elsewhere,
// leaves the workspace, or names no path.
export function beside(file: string, address: string): string | undefined {
  if (/^([a-z][a-z0-9+.-]*:|\/\/|#)/i.test(address)) return undefined;
  let path = address.split(/[?#]/)[0];
  if (!path) return undefined;
  try {
    path = decodeURIComponent(path);
  } catch {
    // The address is taken as it is written.
  }
  const names = path.startsWith("/")
    ? []
    : parentOf(file).split("/").filter(Boolean);
  for (const name of path.split("/")) {
    if (name === "" || name === ".") continue;
    if (name !== "..") names.push(name);
    else if (!names.length) return undefined;
    else names.pop();
  }
  return names.join("/") || undefined;
}

// toggle opens or closes a directory in the tree.
export function toggle(session: string, path: string) {
  change(session, (was) => {
    const open = new Set(was.open);
    if (!open.delete(path)) open.add(path);
    return { ...was, open };
  });
}

// reveal opens the directories above the path. If itself is true, the path is
// a directory and opens too.
export function reveal(session: string, path: string, itself = false) {
  change(session, (was) => {
    const open = new Set([...was.open, ...above(path)]);
    if (itself && path) open.add(path);
    return { ...was, open };
  });
}

// collapse closes every directory in the tree.
export function collapse(session: string) {
  change(session, (was) => ({ ...was, open: new Set() }));
}

// openFile opens the file in a tab, unless it has one, and brings it in view.
export function openFile(session: string, path: string) {
  change(session, (was) => ({
    ...was,
    tabs: was.tabs.includes(path) ? was.tabs : [...was.tabs, path],
    at: path,
  }));
}

// closeFiles closes the paths' tabs. If the tab in view closes, the next
// remaining tab comes in view, or else the one before it.
export function closeFiles(session: string, paths: readonly string[]) {
  change(session, (was) => {
    const tabs = was.tabs.filter((path) => !paths.includes(path));
    let at = was.at;
    if (at !== undefined && paths.includes(at)) {
      const from = was.tabs.indexOf(at);
      at =
        was.tabs.slice(from).find((path) => tabs.includes(path)) ?? tabs.at(-1);
    }
    return { ...was, tabs, at };
  });
}

// setSource shows a file as source, or rendered.
export function setSource(session: string, path: string, on: boolean) {
  change(session, (was) => {
    const source = new Set(was.source);
    if (on) source.add(path);
    else source.delete(path);
    return { ...was, source };
  });
}

// The entries of each session's files, by path, as directory listings and
// searches reported them.
const known = new Map<string, Entry>();
const keyed = (session: string, path: string) => session + "\n" + path;

const watchers = new Set<() => void>();
let telling = false;

// note records what a directory listing or a search reported of an entry.
export function note(session: string, path: string, entry: Entry) {
  const key = keyed(session, path);
  const had = known.get(key);
  if (
    had &&
    had.size === entry.size &&
    had.modified_at === entry.modified_at &&
    had.type === entry.type
  ) {
    return;
  }
  known.set(key, entry);
  // Watchers hear once of all the changes made in the same task.
  if (telling) return;
  telling = true;
  queueMicrotask(() => {
    telling = false;
    for (const watcher of watchers) watcher();
  });
}

// useEntry returns the latest known entry at the path.
export function useEntry(session: string, path: string): Entry | undefined {
  return useSyncExternalStore(
    (watcher) => {
      watchers.add(watcher);
      return () => {
        watchers.delete(watcher);
      };
    },
    () => known.get(keyed(session, path)),
  );
}
