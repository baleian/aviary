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

// Keeps the file that is open of each session that showed, for the panels
// of a session. The person is asked before what they wrote in a file and
// did not save is lost: as another file opens in its place, and as they
// leave the session. The workspace of the session is read again as its
// agent's tool calls end.
export function OpenFilesOf({ children }: { children: ReactNode }) {
  const { session } = useParams({ from: "/window/s/$space/chat/$session" });
  const [files, setFiles] = useState<Record<string, OpenFile>>({});
  const file = files[session];
  // What the person wrote, by session: it changes with every key, and
  // nothing is drawn from it.
  const texts = useRef(new Map<string, string>());
  // The file that waits to open until the person has answered, over the
  // one that they wrote in.
  const [waiting, setWaiting] = useState<{ path: string; over: string }>();
  const [asks, setAsks] = useState(false);
  const unsaved = file?.unsaved !== undefined;
  // The browser asks too, as the window closes.
  const blocker = useBlocker({
    shouldBlockFn: () => unsaved,
    enableBeforeUnload: () => unsaved,
    withResolver: true,
  });
  const leaving = blocker.status === "blocked";

  const value = useMemo<OpenFiles>(() => {
    const put = (next?: OpenFile) => {
      texts.current.delete(session);
      setFiles((all) => {
        const rest = { ...all };
        delete rest[session];
        return next ? { ...rest, [session]: next } : rest;
      });
    };
    return {
      file,
      open: (path) => {
        if (file?.path === path) return;
        if (file?.unsaved) {
          setWaiting({ path, over: nameOf(file.path) });
          setAsks(true);
        } else {
          put({ path });
        }
      },
      text: () => texts.current.get(session),
      write: (text, from) => {
        if (text === undefined) texts.current.delete(session);
        else texts.current.set(session, text);
        setFiles((all) => {
          const open = all[session];
          // Told with every key: the same until it tells something else.
          if (
            !open ||
            (text === undefined
              ? !open.unsaved
              : open.unsaved && open.unsaved.from === from)
          ) {
            return all;
          }
          return {
            ...all,
            [session]: {
              path: open.path,
              ...(open.source !== undefined && { source: open.source }),
              ...(text !== undefined && { unsaved: { from } }),
            },
          };
        });
      },
      show: (source) =>
        setFiles((all) => {
          const open = all[session];
          return open && open.source !== source
            ? { ...all, [session]: { ...open, source } }
            : all;
        }),
      moved: (from, to) => {
        if (!file) return;
        if (file.path !== from && !file.path.startsWith(`${from}/`)) return;
        setFiles((all) => ({
          ...all,
          [session]: { ...file, path: to + file.path.slice(from.length) },
        }));
      },
      removed: (path) => {
        if (file && (file.path === path || file.path.startsWith(`${path}/`))) {
          put();
        }
      },
    };
  }, [file, session]);

  // The file whose text would be lost.
  const lost = leaving && file ? nameOf(file.path) : waiting?.over;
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
            value.write();
            blocker.proceed?.();
          } else if (waiting) {
            texts.current.delete(session);
            setFiles((all) => ({ ...all, [session]: { path: waiting.path } }));
          }
        }}
      >
        What you wrote in “{lost}” is not saved.
      </Confirm>
    </OpenFileContext>
  );
}

const nameOf = (path: string) => path.slice(path.lastIndexOf("/") + 1);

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
