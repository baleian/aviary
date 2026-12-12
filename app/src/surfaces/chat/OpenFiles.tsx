import { useQueryClient } from "@tanstack/react-query";
import { useBlocker, useParams } from "@tanstack/react-router";
import {
  type ReactNode,
  Suspense,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { Confirm } from "../../ui/Confirm.tsx";
import {
  type OpenFile,
  OpenFileContext,
  type OpenFiles,
  reread,
} from "./openFile.ts";
import { useTurns } from "./turns.ts";

// How long after an agent's tool call has ended the workspace is read
// again, in milliseconds: calls end one after another.
const settles = 400;

// The files of a session that are open, and the one of them that shows.
interface Shown {
  files: readonly OpenFile[];
  at?: string;
}

const none: Shown = { files: [] };

const nameOf = (path: string) => path.slice(path.lastIndexOf("/") + 1);

// Whether the path is the other, or under it.
const within = (path: string, other: string) =>
  path === other || path.startsWith(`${other}/`);

// The files without those at the paths. If the one that showed is gone,
// the next that is left shows, or else the one before it.
function without(shown: Shown, gone: (path: string) => boolean): Shown {
  const files = shown.files.filter((file) => !gone(file.path));
  if (shown.at === undefined || !gone(shown.at)) return { files, at: shown.at };
  const was = shown.files.findIndex((file) => file.path === shown.at);
  const next =
    shown.files.slice(was + 1).find((file) => !gone(file.path)) ??
    shown.files.slice(0, was).findLast((file) => !gone(file.path));
  return { files, at: next?.path };
}

// Keeps the files that are open of each session that showed, for the
// panels of a session. The person is asked before what they wrote in a
// file and did not save is lost: as the file closes, and as they leave the
// session. The workspace of the session is read again as its agent's tool
// calls end.
export function OpenFilesOf({ children }: { children: ReactNode }) {
  const { session } = useParams({ from: "/window/s/$space/chat/$session" });
  const [all, setAll] = useState<Record<string, Shown>>({});
  const shown = all[session] ?? none;
  // What the person wrote, by session and path: it changes with every
  // key, and nothing is drawn from it.
  const texts = useRef(new Map<string, string>());
  // The files that wait to close until the person has answered, and the
  // names of those that they wrote in.
  const [waiting, setWaiting] = useState<{ paths: string[]; lost: string[] }>();
  const [asks, setAsks] = useState(false);
  const unsaved = shown.files.filter((file) => file.unsaved);
  // The browser asks too, as the window closes.
  const blocker = useBlocker({
    shouldBlockFn: () => unsaved.length > 0,
    enableBeforeUnload: () => unsaved.length > 0,
    withResolver: true,
  });
  const leaving = blocker.status === "blocked";

  // What the panels are given, and what closes files without a word.
  const { value, drop } = useMemo(() => {
    const key = (path: string) => `${session}\n${path}`;
    const change = (to: (shown: Shown) => Shown) =>
      setAll((all) => {
        const was = all[session] ?? none;
        const next = to(was);
        return next === was ? all : { ...all, [session]: next };
      });
    // The file at the path as the change leaves it, if it is open.
    const each = (path: string, to: (file: OpenFile) => OpenFile) =>
      change((shown) => {
        const was = shown.files.find((file) => file.path === path);
        const next = was && to(was);
        return !was || next === was
          ? shown
          : {
              ...shown,
              files: shown.files.map((file) => (file === was ? next! : file)),
            };
      });
    const drop = (gone: (path: string) => boolean) => {
      for (const { path } of shown.files) {
        if (gone(path)) texts.current.delete(key(path));
      }
      change((shown) => without(shown, gone));
    };
    const value: OpenFiles = {
      files: shown.files,
      at: shown.at,
      open: (path) =>
        change((shown) =>
          shown.at === path
            ? shown
            : {
                files: shown.files.some((file) => file.path === path)
                  ? shown.files
                  : [...shown.files, { path }],
                at: path,
              },
        ),
      close: (paths) => {
        const lost = shown.files
          .filter((file) => file.unsaved && paths.includes(file.path))
          .map((file) => nameOf(file.path));
        if (lost.length > 0) {
          setWaiting({ paths: [...paths], lost });
          setAsks(true);
        } else {
          drop((path) => paths.includes(path));
        }
      },
      text: (path) => texts.current.get(key(path)),
      write: (path, text, from) => {
        if (text === undefined) texts.current.delete(key(path));
        else texts.current.set(key(path), text);
        // Told with every key: the same until it tells something else.
        each(path, (file) => {
          if (
            text === undefined
              ? !file.unsaved
              : file.unsaved && file.unsaved.from === from
          ) {
            return file;
          }
          return {
            path: file.path,
            ...(file.source !== undefined && { source: file.source }),
            ...(text !== undefined && { unsaved: { from } }),
          };
        });
      },
      show: (path, source) =>
        each(path, (file) =>
          file.source === source ? file : { ...file, source },
        ),
      moved: (from, to) => {
        const at = (path: string) => to + path.slice(from.length);
        for (const { path } of shown.files) {
          const text = texts.current.get(key(path));
          if (!within(path, from) || text === undefined) continue;
          texts.current.delete(key(path));
          texts.current.set(key(at(path)), text);
        }
        change((shown) =>
          shown.files.some((file) => within(file.path, from))
            ? {
                files: shown.files.map((file) =>
                  within(file.path, from)
                    ? { ...file, path: at(file.path) }
                    : file,
                ),
                at:
                  shown.at !== undefined && within(shown.at, from)
                    ? at(shown.at)
                    : shown.at,
              }
            : shown,
        );
      },
      removed: (path) => drop((other) => within(other, path)),
    };
    return { value, drop };
  }, [shown, session]);

  // The files whose text would be lost.
  const lost = leaving
    ? unsaved.map((file) => nameOf(file.path))
    : waiting?.lost;
  return (
    <OpenFileContext value={value}>
      {children}
      <Suspense>
        <Follows key={session} session={session} />
      </Suspense>
      <Confirm
        open={asks || leaving}
        onClose={() => {
          setAsks(false);
          blocker.reset?.();
        }}
        title="Discard your changes?"
        action="Discard"
        failed="Not discarded"
        onConfirm={async () => {
          if (leaving) {
            for (const { path } of unsaved) value.write(path);
            blocker.proceed?.();
          } else if (waiting) {
            drop((path) => waiting.paths.includes(path));
          }
        }}
      >
        {lost?.length === 1
          ? `What you wrote in “${lost[0]}” is not saved.`
          : `What you wrote in ${lost?.length} files is not saved.`}
      </Confirm>
    </OpenFileContext>
  );
}

// Reads the session's workspace again a moment after a tool call of its
// agent has ended, or its turn. It draws nothing: a turn tells of itself
// many times a second.
function Follows({ session }: { session: string }) {
  const queryClient = useQueryClient();
  // How many turns have ended, and how many tool calls of each of the
  // others.
  let ended = 0;
  let work = "";
  for (const turn of useTurns(session).shown) {
    if (turn.ended_at) {
      ended++;
      continue;
    }
    const done = (turn.items ?? []).filter(
      (item) => item.type === "tool_call" && item.status === "completed",
    ).length;
    work += ` ${turn.id}:${done}`;
  }
  work = `${ended}${work}`;
  const seen = useRef(work);
  useEffect(() => {
    if (seen.current === work) return;
    seen.current = work;
    const later = setTimeout(() => void reread(queryClient, session), settles);
    return () => clearTimeout(later);
  }, [queryClient, session, work]);
  return null;
}
