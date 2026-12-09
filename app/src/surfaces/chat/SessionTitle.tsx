import { Menu } from "@base-ui/react/menu";
import { useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { ChevronDown, CircleStop, Pencil, Trash2 } from "lucide-react";
import { useCallback, useRef, useState } from "react";
import type { Session } from "../../client/api.ts";
import { useApi, useMe } from "../../shell/queries.ts";
import { Confirm } from "../../ui/Confirm.tsx";
import { Icon } from "../../ui/Icon.tsx";
import menu from "../../ui/menu.module.css";
import { dropSession, keepSession } from "./queries.ts";
import styles from "./SessionTitle.module.css";

// The title of a session, at the head of its conversation. Those who may
// act in the session have a menu there, which gives the session another
// title and ends it, or deletes what is kept of it once it has ended. busy
// tells that a turn of the session goes on: the session does not end until
// then.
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
  const navigate = useNavigate();
  const [renaming, setRenaming] = useState(false);
  const [ending, setEnding] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [refused, setRefused] = useState<string>();
  const title = session.title || "Untitled";
  const keep = (changed: Session) =>
    keepSession(queryClient, space, me, changed);
  // The keyboard goes back to the title once it has left the field.
  const returns = useRef(false);
  const button = useCallback((element: HTMLButtonElement | null) => {
    if (element && returns.current) element.focus();
    returns.current = false;
  }, []);

  if (!mine) return <h1>{title}</h1>;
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
            setRefused(error instanceof Error ? error.message : String(error));
          });
        }}
      />
    );
  }
  return (
    <>
      <Menu.Root>
        <h1 className={styles.heading}>
          <Menu.Trigger ref={button} className={styles.title}>
            <span>{title}</span>
            <Icon glyph={ChevronDown} size={14} />
          </Menu.Trigger>
        </h1>
        <Menu.Portal>
          <Menu.Positioner align="start" sideOffset={6}>
            <Menu.Popup className={menu.popup}>
              <Menu.Item
                className={menu.item}
                onClick={() => setRenaming(true)}
              >
                <Icon glyph={Pencil} />
                Rename
              </Menu.Item>
              {!session.ended_at && (
                <Menu.Item
                  className={menu.item}
                  disabled={busy}
                  onClick={() => setEnding(true)}
                >
                  <Icon glyph={CircleStop} />
                  End session
                </Menu.Item>
              )}
              {session.ended_at && (
                <Menu.Item
                  className={menu.item}
                  onClick={() => setDeleting(true)}
                >
                  <Icon glyph={Trash2} />
                  Delete
                </Menu.Item>
              )}
            </Menu.Popup>
          </Menu.Positioner>
        </Menu.Portal>
      </Menu.Root>
      {refused && (
        <span className={styles.refused}>Not renamed: {refused}</span>
      )}
      <Confirm
        open={ending}
        onClose={() => setEnding(false)}
        title="End this session?"
        action="End session"
        failed="Not ended"
        onConfirm={() => api.end(session.id).then(keep)}
      >
        Its sandbox is deleted, with everything in it.
      </Confirm>
      <Confirm
        open={deleting}
        onClose={() => setDeleting(false)}
        title="Delete this session?"
        action="Delete"
        failed="Not deleted"
        onConfirm={async () => {
          await api.deleteRecord(session.id);
          // The window leaves the session before what was read of it goes.
          await navigate({ to: "/s/$space/chat/archived", params: { space } });
          dropSession(queryClient, session.id);
        }}
      >
        Its messages and files are deleted, and cannot be read again.
      </Confirm>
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
