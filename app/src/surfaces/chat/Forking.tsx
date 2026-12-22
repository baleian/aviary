import { useSuspenseQuery } from "@tanstack/react-query";
import { Link, Navigate, useParams } from "@tanstack/react-router";
import {
  FileDiff,
  FolderTree,
  PanelRight,
  SquareTerminal,
  UnfoldHorizontal,
} from "lucide-react";
import { useLayoutEffect, useRef } from "react";
import { useApi, useDraft, useMe } from "../../shell/queries.ts";
import { useSettings } from "../../shell/settings.ts";
import { usePanel } from "../../shell/workspace/arrangement.ts";
import { PanelTools } from "../../shell/workspace/PanelTools.tsx";
import { Dot } from "../../ui/Dot.tsx";
import { IconButton } from "../../ui/IconButton.tsx";
import { Mark } from "../../ui/Mark.tsx";
import sheet from "../../ui/sheet.module.css";
import { agentsQuery } from "../agents/queries.ts";
import { Composer } from "./Composer.tsx";
import styles from "./Conversation.module.css";
import { forkTitle, useForkOf } from "./fork.ts";
import { sessionQuery } from "./queries.ts";
import { useTurns } from "./turns.ts";
import { TurnView } from "./turn/TurnView.tsx";

// A fork while the server makes it, at the address of the session that it
// is a fork of: the session's conversation under the fork's title, where
// nothing is sent yet, with the head of the fork's. The fork takes its place
// once it is made, and the address leads to the session when the app knows
// of no fork of it, as once the app is opened anew.
export function Forking() {
  const { space, session: id } = useParams({
    from: "/window/s/$space/chat/$session/fork",
  });
  const api = useApi();
  const me = useMe();
  const session = useSuspenseQuery(sessionQuery(api, id)).data;
  const agent = useSuspenseQuery(agentsQuery(api, space)).data.find(
    (other) => other.id === session.agent_id,
  );
  const { shown } = useTurns(id);
  const fork = useForkOf(id);
  const draft = useDraft(`fork.${id}`);
  const [info, toggleInfo] = usePanel("session");
  const [changes, toggleChanges] = usePanel("changes");
  const [terminal, toggleTerminal] = usePanel("terminal");
  const [files, toggleFiles] = usePanel("files");
  const [{ width }, change] = useSettings();
  // The conversation shows at its end, as the fork opens.
  const thread = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const scrolled = thread.current;
    if (scrolled) scrolled.scrollTop = scrolled.scrollHeight;
  }, [shown.length]);

  if (!fork || fork.status === "success") {
    return (
      <Navigate
        to="/s/$space/chat/$session"
        params={{ space, session: fork?.data?.id ?? id }}
        replace
      />
    );
  }
  const title = forkTitle(session);
  return (
    <section
      className={`${sheet.sheet} ${styles.conversation}`}
      aria-label={title}
      data-width={width}
    >
      <header className={styles.head}>
        <Mark small name={agent?.name ?? "?"} />
        <span className={styles.agent}>{agent?.name}</span>
        <span className={styles.slash}>/</span>
        <h1>{title}</h1>
        {fork.status !== "error" && (
          <span className={styles.state}>
            <Dot state="running" silent />
            Forking
          </span>
        )}
        <span className={styles.tools}>
          <IconButton
            label="Full width"
            glyph={UnfoldHorizontal}
            pressed={width === "full"}
            onClick={() =>
              change({ width: width === "full" ? "column" : "full" })
            }
          />
          <IconButton
            label="Changes"
            glyph={FileDiff}
            pressed={changes}
            onClick={toggleChanges}
          />
          {terminal && (
            <IconButton
              label="Terminal"
              glyph={SquareTerminal}
              pressed
              onClick={toggleTerminal}
            />
          )}
          <IconButton
            label="Files"
            glyph={FolderTree}
            pressed={files}
            onClick={toggleFiles}
          />
          <IconButton
            label="Session"
            glyph={PanelRight}
            pressed={info}
            onClick={toggleInfo}
          />
          <PanelTools name="chat" />
        </span>
      </header>
      <div className={styles.thread} ref={thread}>
        <div className={styles.column}>
          {shown.map((turn) => (
            <TurnView
              session={id}
              key={turn.id}
              turn={turn}
              mine={!turn.sender || turn.sender.subject === me.subject}
              agent={agent?.name ?? "the agent"}
            />
          ))}
        </div>
      </div>
      {fork.status === "error" ? (
        <p className={styles.unforked} role="alert">
          Not forked: {fork.error?.message}{" "}
          <Link to="/s/$space/chat/$session" params={{ space, session: id }}>
            Back to the session
          </Link>
        </p>
      ) : (
        <Composer
          disabled
          draft={draft}
          agent={agent?.name ?? "the agent"}
          onSend={() => Promise.resolve()}
          onAttach={(file) => api.upload(session.agent_id, file)}
        />
      )}
    </section>
  );
}
