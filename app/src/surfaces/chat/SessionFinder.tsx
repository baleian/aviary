import { Autocomplete } from "@base-ui/react/autocomplete";
import { Menu } from "@base-ui/react/menu";
import { Dialog } from "@base-ui/react/dialog";
import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { useNavigate, useParams } from "@tanstack/react-router";
import {
  ArrowDown,
  ArrowUp,
  CornerDownLeft,
  Check,
  ChevronDown,
  CircleX,
  Search,
  X,
} from "lucide-react";
import { useEffect, useRef, useState } from "react";
import type { Session, SessionFilters } from "../../client/api.ts";
import { useApi, useMe } from "../../shell/queries.ts";
import { actsIn } from "../../shell/roles.ts";
import { useSettings } from "../../shell/settings.ts";
import { Icon } from "../../ui/Icon.tsx";
import { IconButton } from "../../ui/IconButton.tsx";
import menu from "../../ui/menu.module.css";
import { Mark } from "../../ui/Mark.tsx";
import { Segmented } from "../../ui/Segmented.tsx";
import { dayAndTime } from "../../ui/when.ts";
import { agentsQuery } from "../agents/queries.ts";
import { asks, sessionTitle, since, stateOf } from "../overview/counts.ts";
import { CalledMark } from "./Caller.tsx";
import { listedSessions, sessionsQuery, useResponseCount } from "./queries.ts";
import { StatusLabel } from "./SessionState.tsx";
import styles from "./SessionFinder.module.css";

const shortcut = /Mac|iPhone|iPad/.test(navigator.platform) ? "⌘ K" : "Ctrl K";
const filters = [
  { value: "all", name: "All sessions" },
  { value: "needs", name: "Needs you" },
  { value: "active", name: "Active" },
  { value: "failed", name: "Failed" },
  { value: "ended", name: "Ended" },
] as const;
const more = [
  { value: "open", name: "Open" },
  { value: "waiting", name: "Waiting" },
  { value: "running", name: "Running" },
  { value: "background", name: "In background" },
  { value: "queued", name: "Queued" },
  { value: "idle", name: "Idle" },
] as const;
type Filter = (typeof filters | typeof more)[number]["value"];

export type SessionSearch = { filter: Filter; agents: string[] } | undefined;

function criteria(filter: Filter): SessionFilters {
  switch (filter) {
    case "all":
    case "open":
    case "ended":
      return {};
    case "needs":
      return { needsResponse: true, order: "waiting" };
    case "active":
      return { status: ["running", "background", "queued"] };
    default:
      return { status: [filter] };
  }
}

// A temporary view of this space, which a button or the keys open. Searching
// other agents or owners here leaves the filters of the person's list and
// where it is scrolled to intact. side is where the button is named.
export function SessionFinder({
  space,
  handle,
  side,
}: {
  handle: Dialog.Handle<SessionSearch>;
  space: string;
  side: "bottom" | "right";
}) {
  const field = useRef<HTMLInputElement>(null);
  const previous = useRef<HTMLElement | null>(null);
  useEffect(() => {
    const summon = (event: KeyboardEvent) => {
      if (
        handle.isOpen ||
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
      handle.openWithPayload(undefined);
    };
    window.addEventListener("keydown", summon);
    return () => window.removeEventListener("keydown", summon);
  }, [handle]);

  return (
    <Dialog.Root
      handle={handle}
      onOpenChange={(open, details) => {
        if (open && details.reason === "trigger-press") previous.current = null;
      }}
    >
      {({ payload }) => (
        <>
          <Dialog.Trigger
            render={
              <IconButton
                label="Find a session"
                glyph={Search}
                keys={shortcut}
                side={side}
                aria-keyshortcuts="Control+K Meta+K"
              />
            }
          />
          <Dialog.Portal>
            <Dialog.Backdrop className={styles.shade} />
            <Dialog.Popup
              className={styles.popup}
              initialFocus={field}
              finalFocus={() => previous.current ?? true}
              aria-label="Find a session"
            >
              <Results
                space={space}
                field={field}
                initial={payload}
                dismiss={() => handle.close()}
              />
            </Dialog.Popup>
          </Dialog.Portal>
        </>
      )}
    </Dialog.Root>
  );
}

function Results({
  space,
  field,
  initial,
  dismiss,
}: {
  initial: SessionSearch;
  space: string;
  field: React.RefObject<HTMLInputElement | null>;
  dismiss: () => void;
}) {
  const api = useApi();
  const me = useMe();
  const anyone = me.kind === "anyone";
  const [settings] = useSettings();
  const [whose, setWhose] = useState(settings.sessions);
  const signedIn = me.kind === "person";
  const [text, search] = useState("");
  const [chosen, setChosen] = useState(initial?.agents ?? []);
  const [filter, setFilter] = useState<Filter>(initial?.filter ?? "all");
  const extra = more.find((choice) => choice.value === filter);
  const q = text.trim();
  const [ready, setReady] = useState("");
  const [composing, setComposing] = useState(false);
  // Change the query key immediately to cancel the previous request. Wait
  // for a pause in typing or the end of composition before starting another.
  useEffect(() => {
    if (composing || !q) return;
    const timer = setTimeout(() => setReady(q), 180);
    return () => clearTimeout(timer);
  }, [q, composing]);
  const paused = composing || (!!q && ready !== q);
  const { session: current } = useParams({ strict: false });
  const navigate = useNavigate();
  const agents = useQuery(agentsQuery(api, space));
  const names = new Map(agents.data?.map((a) => [a.id, a.name]));
  const sessions = useInfiniteQuery({
    ...sessionsQuery(
      api,
      space,
      signedIn && whose === "mine",
      chosen,
      filter === "all" ? "both" : filter === "ended" ? "ended" : "open",
      { q, ...criteria(filter) },
    ),
    enabled: !paused,
  });
  const matches = paused ? [] : listedSessions(sessions.data);
  const countRequests =
    filter === "needs" && !q && !paused && sessions.hasNextPage;
  const total = useResponseCount(
    api,
    space,
    signedIn && whose === "mine",
    chosen,
    matches.length,
    countRequests,
  );
  const count = total ?? matches.length;
  const loading = paused || sessions.isPending;
  const status = (session: Session) => stateOf(session, actsIn(me, session));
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
        <Icon glyph={Search} />
        <Autocomplete.Input
          ref={field}
          aria-label="Search session history"
          onCompositionStart={() => setComposing(true)}
          onCompositionEnd={() => setComposing(false)}
          placeholder={`Title, agent${anyone ? "" : ", owner"} or session ID`}
        />
        {text && (
          <button
            type="button"
            aria-label="Clear search"
            onClick={() => {
              search("");
              field.current?.focus();
            }}
          >
            <Icon glyph={CircleX} />
          </button>
        )}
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
              {name}
            </button>
          ))}
          <Menu.Root>
            <Menu.Trigger
              aria-label="More session statuses"
              aria-pressed={!!extra}
            >
              {extra?.name ?? "More"} <Icon glyph={ChevronDown} size={13} />
            </Menu.Trigger>
            <Menu.Portal>
              <Menu.Positioner sideOffset={5} align="end">
                <Menu.Popup className={menu.popup} finalFocus={field}>
                  {more.map(({ value, name }) => (
                    <Menu.Item
                      key={value}
                      className={menu.item}
                      onClick={() => setFilter(value)}
                    >
                      <span className={menu.check}>
                        {value === filter && <Icon glyph={Check} />}
                      </span>
                      {name}
                    </Menu.Item>
                  ))}
                </Menu.Popup>
              </Menu.Positioner>
            </Menu.Portal>
          </Menu.Root>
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
      <div className={styles.scope}>
        {chosen.length > 0 && (
          <button
            type="button"
            className={styles.agents}
            title={chosen
              .map((id) => names.get(id) ?? "Unknown agent")
              .join(", ")}
            aria-label="Clear agent filter"
            onClick={() => {
              setChosen([]);
              field.current?.focus();
            }}
          >
            <span>
              {chosen.length === 1
                ? (names.get(chosen[0]!) ?? "Unknown agent")
                : `${chosen.length} agents`}
            </span>
            <Icon glyph={X} size={12} />
          </button>
        )}
        <span role="status">
          {loading
            ? "Searching"
            : sessions.isError && !matches.length
              ? "Search unavailable"
              : countRequests && total === undefined
                ? null
                : `${count}${sessions.hasNextPage && total === undefined ? "+" : ""} ${count === 1 ? "session" : "sessions"}`}
        </span>
      </div>
      <Autocomplete.List
        className={styles.results}
        aria-label="Matching sessions"
        aria-busy={loading}
      >
        {(session: Session, index: number) => {
          const agent = names.get(session.agent_id) ?? "Unknown agent";
          const state = status(session);
          const asked = asks(session);
          return (
            <Autocomplete.Item
              key={session.id}
              value={session}
              index={index}
              className={styles.result}
              onClick={() => visit(session)}
            >
              <Mark size={18} name={agent} />
              <span className={styles.details}>
                <span className={styles.name}>
                  {session.parent_session && (
                    <CalledMark className={styles.called} />
                  )}
                  {sessionTitle(session)}
                </span>
                <span className={styles.meta}>
                  {asked && (
                    <span className={styles.asks} data-state={state}>
                      {asked}
                    </span>
                  )}
                  <span>
                    {agent}
                    {session.owner?.name && ` · ${session.owner.name}`}
                    {session.title?.trim() && (
                      <code> · {session.id.slice(-8)}</code>
                    )}
                  </span>
                </span>
              </span>
              <span className={styles.info}>
                <StatusLabel state={state} />
                {current === session.id ? (
                  <span className={styles.current}>Current</span>
                ) : (
                  <time dateTime={since(session)}>
                    {dayAndTime(since(session))}
                  </time>
                )}
              </span>
            </Autocomplete.Item>
          );
        }}
      </Autocomplete.List>
      {loading && (
        <div className={styles.searching} aria-hidden>
          <span />
          <span />
          <span />
        </div>
      )}
      {!loading && !sessions.isError && !matches.length && (
        <div className={styles.empty}>
          <strong>
            {q ? "No matching sessions" : "No sessions in this view"}
          </strong>
          {filter !== "all" ||
          chosen.length > 0 ||
          (signedIn && whose === "mine") ? (
            <button
              type="button"
              onClick={() => {
                setChosen([]);
                setWhose("all");
                setFilter("all");
                field.current?.focus();
              }}
            >
              Search all sessions in {space}
            </button>
          ) : q ? (
            <span>
              Try another title, agent{anyone ? "" : ", owner"} or session ID.
            </span>
          ) : null}
        </div>
      )}
      {!paused && sessions.isError && (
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
        {!paused &&
          sessions.hasNextPage &&
          !sessions.isError &&
          total !== matches.length && (
            <button
              type="button"
              disabled={sessions.isFetching}
              onClick={() => sessions.fetchNextPage()}
            >
              {sessions.isFetchingNextPage ? "Loading…" : "Show more results"}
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
