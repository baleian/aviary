import { useQueryClient } from "@tanstack/react-query";
import { CircleStop, Pencil, Trash2 } from "lucide-react";
import { useCallback, useRef, useState } from "react";
import type { Session } from "../../client/api.ts";
import { useApi, useMe } from "../../shell/queries.ts";
import { Fork } from "../../ui/glyphs.tsx";
import { MoreMenu } from "../../ui/MoreMenu.tsx";
import { Ending } from "./Ending.tsx";
import { forkable, useFork } from "./fork.ts";
import { keepSession } from "./queries.ts";
import styles from "./SessionTitle.module.css";

// The title of a session, at the head of its conversation, with a menu
// beside it. The menu forks the session for whoever reads it, and for those
// who may act in the session gives it another title and ends it, or deletes
// what is kept of it once it has ended. busy tells that a turn of the
// session goes on: the session does not end or fork until then.
export function SessionTitle({
  session,
  space,
  mine,
  busy,
}: {
  session: Session;
  space: string;
  mine: boolean;
  busy: boolean;
}) {
  const api = useApi();
  const me = useMe();
  const queryClient = useQueryClient();
  const [renaming, setRenaming] = useState(false);
  const [ending, setEnding] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [refused, setRefused] = useState<string>();
  const fork = useFork(space);
  const forks = forkable(session) && !busy;
  const title = session.title || "Untitled";
  const keep = (changed: Session) =>
    keepSession(queryClient, space, me, changed);
  // The keyboard goes back to the menu once it has left the field.
  const returns = useRef(false);
  const button = useCallback((element: HTMLButtonElement | null) => {
    if (element && returns.current) element.focus();
    returns.current = false;
  }, []);

  if (renaming) {
    return (
      <Rename
        title={session.title ?? ""}
        onDone={(next, byKey) => {
          setRenaming(false);
          returns.current = byKey;
          if (next === undefined || next === (session.title ?? "")) return;
          setRefused(undefined);
          api.retitle(session.id, next).then(keep, (error: unknown) => {
            setRefused(
              `Not renamed: ${error instanceof Error ? error.message : String(error)}`,
            );
          });
        }}
      />
    );
  }
  return (
    <>
      <h1>{title}</h1>
      <MoreMenu
        label="Session menu"
        className={styles.more}
        triggerRef={button}
        groups={[
          [
            ...(mine
              ? [
                  {
                    name: "Rename",
                    glyph: Pencil,
                    key: "R",
                    run: () => setRenaming(true),
                  },
                ]
              : []),
            ...(forks
              ? [
                  {
                    name: "Fork",
                    glyph: Fork,
                    key: "F",
                    disabled: fork.isPending,
                    run: () => {
                      setRefused(undefined);
                      fork.mutate(session, {
                        onError: (error) =>
                          setRefused(`Not forked: ${error.message}`),
                      });
                    },
                  },
                ]
              : []),
          ],
          !mine
            ? []
            : session.ended_at
              ? [
                  {
                    name: "Delete",
                    glyph: Trash2,
                    key: "⌫",
                    danger: true,
                    run: () => setDeleting(true),
                  },
                ]
              : [
                  {
                    name: "End session",
                    glyph: CircleStop,
                    key: "E",
                    disabled: busy,
                    run: () => setEnding(true),
                  },
                ],
        ]}
      />
      {refused && <span className={styles.refused}>{refused}</span>}
      <Ending
        space={space}
        session={session}
        to="end"
        open={ending}
        onClose={() => setEnding(false)}
      />
      <Ending
        space={space}
        session={session}
        to="delete"
        open={deleting}
        onClose={() => setDeleting(false)}
      />
    </>
  );
}

// Where the person writes another title. Enter and leaving the field take
// it, and Escape leaves the title as it was: onDone is told the title, or
// nothing, and whether a key ended it.
function Rename({
  title,
  onDone,
}: {
  title: string;
  onDone: (title: string | undefined, byKey: boolean) => void;
}) {
  // The field is left once, however that comes about.
  const done = useRef(false);
  const finish = (next: string | undefined, byKey: boolean) => {
    if (done.current) return;
    done.current = true;
    onDone(next, byKey);
  };
  return (
    <input
      className={styles.rename}
      aria-label="Title"
      defaultValue={title}
      maxLength={200}
      autoFocus
      onFocus={(event) => event.currentTarget.select()}
      onBlur={(event) => finish(event.currentTarget.value.trim(), false)}
      onKeyDown={(event) => {
        // The Enter that ends the composition of a character is not one.
        if (event.nativeEvent.isComposing || event.keyCode === 229) return;
        if (event.key !== "Enter" && event.key !== "Escape") return;
        // The key is not also pressed on the title, where the keyboard
        // goes next.
        event.preventDefault();
        finish(
          event.key === "Enter" ? event.currentTarget.value.trim() : undefined,
          true,
        );
      }}
    />
  );
}
