import { Autocomplete } from "@base-ui/react/autocomplete";
import { Dialog } from "@base-ui/react/dialog";
import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { useNavigate, useParams } from "@tanstack/react-router";
import {
  Archive,
  ArrowDown,
  ArrowUp,
  CornerDownLeft,
  Search,
  X,
} from "lucide-react";
import { useEffect, useRef, useState } from "react";
import type { Session } from "../../client/api.ts";
import { useApi, useMe } from "../../shell/queries.ts";
import { actsIn } from "../../shell/roles.ts";
import { useSettings } from "../../shell/settings.ts";
import { Icon } from "../../ui/Icon.tsx";
import { finds } from "../../ui/lists.ts";
import { Mark } from "../../ui/Mark.tsx";
import { Segmented } from "../../ui/Segmented.tsx";
import { dayAndTime } from "../../ui/when.ts";
import { agentsQuery } from "../agents/queries.ts";
import { sessionTitle, stateOf } from "../overview/counts.ts";
import { sessionsQuery } from "./queries.ts";
import { StatusLabel } from "./SessionState.tsx";
import styles from "./SessionFinder.module.css";

const shortcut = /Mac|iPhone|iPad/.test(navigator.platform) ? "⌘ K" : "Ctrl K";
const filters = [
  { value: "open", name: "Recent" },
  { value: "needs", name: "Needs you" },
  { value: "active", name: "Active" },
  { value: "failed", name: "Failed" },
  { value: "ended", name: "Archived" },
] as const;
type Filter = (typeof filters)[number]["value"];

// A temporary view of this space. Searching other agents or owners here
// leaves the person's sidebar filters and scroll position intact.
export function SessionFinder({
  space,
  collapsed,
}: {
  space: string;
  collapsed: boolean;
}) {
  const [open, setOpen] = useState(false);
  const field = useRef<HTMLInputElement>(null);
  const previous = useRef<HTMLElement | null>(null);
  useEffect(() => {
    const summon = (event: KeyboardEvent) => {
      if (
        open ||
        event.defaultPrevented ||
        event.isComposing ||
        event.shiftKey ||
        event.altKey ||
        !(event.metaKey || event.ctrlKey) ||
        (event.code !== "KeyK" && event.key.toLowerCase() !== "k")
      )
        return;
      const target = event.target;
      if (
        target instanceof HTMLElement &&
        target.closest(
          '[role="dialog"],[role="menu"],[role="alertdialog"],[role="combobox"],[data-slot="terminal"],[data-slot="file"]',
        )
      )
        return;
      event.preventDefault();
      previous.current =
        document.activeElement instanceof HTMLElement
          ? document.activeElement
          : null;
      setOpen(true);
    };
    window.addEventListener("keydown", summon);
    return () => window.removeEventListener("keydown", summon);
  }, [open]);

  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Trigger
        className={styles.trigger}
        data-rail={collapsed || undefined}
        aria-label="Find a session"
        aria-keyshortcuts="Control+K Meta+K"
        title={collapsed ? `Find a session (${shortcut})` : undefined}
        onClick={() => {
          previous.current = null;
        }}
      >
        <Icon glyph={Search} />
        {!collapsed && (
          <>
            Find a session <kbd>{shortcut}</kbd>
          </>
        )}
      </Dialog.Trigger>
      <Dialog.Portal>
        <Dialog.Backdrop className={styles.shade} />
        <Dialog.Popup
          className={styles.popup}
          initialFocus={field}
          finalFocus={() => previous.current ?? true}
          aria-label="Find a session"
        >
          <Results space={space} field={field} dismiss={() => setOpen(false)} />
        </Dialog.Popup>
      </Dialog.Portal>
    </Dialog.Root>
  );
}

function Results({
  space,
  field,
  dismiss,
}: {
  space: string;
  field: React.RefObject<HTMLInputElement | null>;
  dismiss: () => void;
}) {
  const api = useApi();
  const me = useMe();
  const [settings] = useSettings();
  const [whose, setWhose] = useState(settings.sessions);
  const signedIn = me.kind === "person";
  const [text, search] = useState("");
  const [filter, setFilter] = useState<Filter>("open");
  const { session: current } = useParams({ strict: false });
  const navigate = useNavigate();
  const agents = useQuery(agentsQuery(api, space));
  const names = new Map(agents.data?.map((a) => [a.id, a.name]));
  const sessions = useInfiniteQuery(
    sessionsQuery(
      api,
      space,
      signedIn && whose === "mine",
      [],
      filter === "ended" ? "ended" : "open",
    ),
  );
  const loaded = sessions.data?.pages.flatMap((page) => page.sessions) ?? [];
  const status = (session: Session) => stateOf(session, actsIn(me, session));
  const matches = loaded.filter((session) => {
    const state = status(session);
    if (filter === "active" && state !== "running" && state !== "queued")
      return false;
    if ((filter === "needs" || filter === "failed") && state !== filter)
      return false;
    return finds(text, [
      sessionTitle(session),
      session.id,
      names.get(session.agent_id),
      session.owner?.name,
    ]);
  });
  const visit = (session: Session) => {
    dismiss();
    void navigate({
      to: "/s/$space/chat/$session",
      params: { space, session: session.id },
    });
  };
  return (
    <Autocomplete.Root
      inline
      open
      autoHighlight="always"
      keepHighlight
      items={matches}
      filter={null}
      value={text}
      onValueChange={search}
      itemToStringValue={sessionTitle}
    >
      <div className={styles.input}>
        <Icon glyph={Search} size={19} />
        <Autocomplete.Input
          ref={field}
          aria-label="Find recent sessions"
          placeholder="Title, agent, owner or session ID"
        />
        <Dialog.Close aria-label="Close search">
          <Icon glyph={X} />
        </Dialog.Close>
      </div>
      <div className={styles.toolbar}>
        <div
          className={styles.filters}
          role="group"
          aria-label="Session status"
        >
          {filters.map(({ value, name }) => (
            <button
              key={value}
              type="button"
              aria-pressed={filter === value}
              onClick={() => {
                setFilter(value);
                field.current?.focus();
              }}
            >
              {value === "ended" && <Icon glyph={Archive} size={14} />}
              {name}
            </button>
          ))}
        </div>
        {signedIn && (
          <Segmented
            small
            label="Search scope"
            value={whose}
            onChange={setWhose}
            choices={[
              { value: "mine", name: "Mine" },
              { value: "all", name: "All" },
            ]}
          />
        )}
      </div>
      <div className={styles.scope} role="status">
        <span>{space} · All agents</span>
        <span>
          {sessions.isPending
            ? "Loading…"
            : `${matches.length} of ${loaded.length} loaded`}
        </span>
      </div>
      <Autocomplete.List
        className={styles.results}
        aria-label="Recent sessions"
      >
        {(session: Session, index: number) => {
          const agent = names.get(session.agent_id) ?? "Unknown agent";
          return (
            <Autocomplete.Item
              key={session.id}
              value={session}
              index={index}
              className={styles.result}
              onClick={() => visit(session)}
            >
              <Mark name={agent} />
              <span className={styles.details}>
                <span className={styles.name}>{sessionTitle(session)}</span>
                <span className={styles.meta}>
                  {agent}
                  {session.owner?.name && ` · ${session.owner.name}`}
                  {session.title?.trim() && (
                    <code> · {session.id.slice(-8)}</code>
                  )}
                </span>
              </span>
              <span className={styles.info}>
                <StatusLabel state={status(session)} />
                {current === session.id ? (
                  <span className={styles.current}>Current</span>
                ) : (
                  <time dateTime={session.active_at}>
                    {dayAndTime(session.active_at)}
                  </time>
                )}
              </span>
            </Autocomplete.Item>
          );
        }}
      </Autocomplete.List>
      {!sessions.isPending && !sessions.isError && !matches.length && (
        <p className={styles.empty}>
          {sessions.hasNextPage
            ? "No matches in the sessions loaded so far."
            : "No sessions match these filters."}
        </p>
      )}
      {sessions.isError && (
        <div className={styles.empty}>
          Could not load sessions.{" "}
          <button
            type="button"
            onClick={() =>
              sessions.isFetchNextPageError
                ? sessions.fetchNextPage()
                : sessions.refetch()
            }
          >
            Try again
          </button>
        </div>
      )}
      <footer className={styles.foot}>
        {sessions.hasNextPage && !sessions.isError && (
          <button
            type="button"
            disabled={sessions.isFetchingNextPage}
            onClick={() => sessions.fetchNextPage()}
          >
            {sessions.isFetchingNextPage ? "Loading…" : "Load older sessions"}
          </button>
        )}
        <span>
          <Icon glyph={ArrowUp} size={13} />
          <Icon glyph={ArrowDown} size={13} /> Move{" "}
          <Icon glyph={CornerDownLeft} size={13} /> Open <kbd>Esc</kbd> Close
        </span>
      </footer>
    </Autocomplete.Root>
  );
}
