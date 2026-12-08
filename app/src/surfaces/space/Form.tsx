import { useBlocker } from "@tanstack/react-router";
import { X } from "lucide-react";
import { type ReactNode, useRef, useState } from "react";
import { type Agent, ApiError, type Check } from "../../client/api.ts";
import { Button } from "../../ui/Button.tsx";
import { Confirm } from "../../ui/Confirm.tsx";
import { Dot } from "../../ui/Dot.tsx";
import { IconButton } from "../../ui/IconButton.tsx";
import sheet from "../../ui/sheet.module.css";
import { outcome } from "./checks.ts";
import styles from "./Registry.module.css";

// The form of something that a space registers, around its fields: what
// names it and closes it, and under the fields what checks it, keeps it
// and deletes it. Keeping checks first where there is something to check,
// and asks before it keeps what is not well. Someone else's change since
// the form opened is told, with a way to see it. The person is asked
// before what they wrote is lost.
export function Form({
  kind,
  title,
  was,
  draft,
  valid,
  listed,
  check,
  save,
  remove,
  reread,
  toList,
  toOne,
  close,
  users,
  blocked,
  removing,
  children,
}: {
  // What it is the form of, in words, as "model provider".
  kind: string;
  title: string;
  // What the form changes, if it is kept already.
  was?: { id: string; name: string };
  // What the form has, as a request would send it, and whether it lacks
  // nothing.
  draft: object;
  valid: boolean;
  // What an endpoint lists, which a check counts, and the check of what the
  // form has: neither for what is not checked.
  listed?: "models" | "tools";
  check?: () => Promise<Check>;
  // Keeps what the form has, and resolves with what was kept.
  save: () => Promise<{ id: string }>;
  remove?: () => Promise<void>;
  // Reads anew what the form changes, for the form to open again on it.
  reread?: () => Promise<unknown>;
  // Goes to the list, and to something that is kept. close is where what
  // closes the form goes, if not to the list.
  toList: () => Promise<void>;
  toOne: (id: string) => Promise<void>;
  close?: () => Promise<void>;
  // The agents that use what the form changes, whether that keeps it from
  // being deleted, and what deleting it does.
  users: Agent[];
  blocked: boolean;
  removing: string;
  // The fields, which say what is wrong with them once the person has
  // tried to keep them.
  children: (tried: boolean) => ReactNode;
}) {
  const [tried, setTried] = useState(false);
  const [doing, setDoing] = useState<"checking" | "saving">();
  // What a check found and what the server refused are of the form as it
  // was then: a change puts them out of date.
  const written = JSON.stringify(draft);
  const [checked, setChecked] = useState<{ of: string; check: Check }>();
  const [refusal, setRefusal] = useState<{
    of: string;
    why: string;
    changed: boolean;
  }>();
  const [deleting, setDeleting] = useState(false);
  const [opened] = useState(written);
  const dirty = written !== opened;
  // The person is asked before what they wrote is lost, but not once it
  // is kept. The browser asks too, as the window closes.
  const left = useRef(false);
  const blocker = useBlocker({
    shouldBlockFn: () => dirty && !left.current,
    enableBeforeUnload: () => dirty && !left.current,
    withResolver: true,
  });

  const found =
    checked?.of === written && listed
      ? outcome(checked.check, listed)
      : undefined;
  const refused = refusal?.of === written ? refusal : undefined;
  // Whether the person is asked if they keep what is not well.
  const asking = found !== undefined && !found.well;
  const says = (error: unknown) =>
    setRefusal({
      of: written,
      why: error instanceof Error ? error.message : String(error),
      changed: error instanceof ApiError && error.status === 412,
    });
  const run = async (anyway: boolean, keeps: boolean) => {
    setTried(true);
    if (!valid) return;
    setRefusal(undefined);
    try {
      if (check && listed && !anyway) {
        setDoing("checking");
        const check_ = await check();
        setChecked({ of: written, check: check_ });
        if (!keeps || !outcome(check_, listed).well) return;
      }
      setDoing("saving");
      const saved = await save();
      left.current = true;
      if (was) {
        await reread?.();
        left.current = false;
      } else {
        await toOne(saved.id);
      }
    } catch (error) {
      says(error);
    } finally {
      setDoing(undefined);
    }
  };

  return (
    <section className={`${sheet.sheet} ${styles.one}`} aria-label={title}>
      <header className={styles.head}>
        <h2>{title}</h2>
        <span className={styles.tools}>
          <IconButton
            label="Close"
            glyph={X}
            onClick={() => void (close ?? toList)()}
          />
        </span>
      </header>
      <form
        className={styles.form}
        noValidate
        onSubmit={(event) => {
          event.preventDefault();
          void run(asking, true);
        }}
      >
        <div className={styles.fields}>{children(tried)}</div>
        <footer className={styles.foot}>
          {found && (
            <p className={styles.found} role="status">
              {found.well ? (
                <i className={styles.well} aria-hidden />
              ) : (
                <Dot state="failed" silent />
              )}
              <span>
                {found.says}
                {found.said && <q>{found.said}</q>}
              </span>
            </p>
          )}
          {refused && (
            <p className={styles.refused} role="alert">
              {refused.changed
                ? "Someone changed it since you opened it."
                : refused.why}
              {refused.changed && reread && (
                <Button tone="quiet" onClick={() => void reread().catch(says)}>
                  See theirs
                </Button>
              )}
            </p>
          )}
          <div className={styles.acts}>
            {was && remove && (
              <Button
                tone="quiet"
                disabled={blocked}
                title={
                  blocked
                    ? users.length === 1
                      ? `The agent ${users[0]!.name} uses it: change it first`
                      : `${users.length} agents use it: change them first`
                    : undefined
                }
                onClick={() => setDeleting(true)}
              >
                Delete
              </Button>
            )}
            <span className={styles.tools}>
              {check && listed && (
                <Button
                  disabled={doing !== undefined}
                  onClick={() => void run(false, false)}
                >
                  {doing === "checking" ? "Checking" : "Check"}
                </Button>
              )}
              <Button
                tone="primary"
                type="submit"
                disabled={doing !== undefined || (was && !dirty)}
              >
                {doing === "saving"
                  ? "Saving"
                  : asking
                    ? "Save anyway"
                    : was
                      ? "Save"
                      : "Register"}
              </Button>
            </span>
          </div>
        </footer>
      </form>
      {was && remove && (
        <Confirm
          open={deleting}
          onClose={() => setDeleting(false)}
          title={`Delete the ${kind} “${was.name}”?`}
          action="Delete"
          failed="Could not delete it"
          onConfirm={async () => {
            await remove();
            left.current = true;
            await toList();
          }}
        >
          {removing}
        </Confirm>
      )}
      <Confirm
        open={blocker.status === "blocked"}
        onClose={() => blocker.reset?.()}
        title="Discard your changes?"
        action="Discard"
        failed="Could not leave"
        onConfirm={async () => blocker.proceed?.()}
      >
        What you wrote here is not saved.
      </Confirm>
    </section>
  );
}

// How many agents use something, for a line of a list.
export function Used({ agents }: { agents: Agent[] }) {
  return (
    <span>
      {agents.length === 0
        ? "No agents"
        : agents.length === 1
          ? "1 agent"
          : `${agents.length} agents`}
    </span>
  );
}

// What a check of an endpoint finds, for a line of a list: that it lists
// what it has, with how much, or how it does not.
export function Answers({
  check,
  listed,
}: {
  check: { isPending: boolean; data?: Check };
  listed: "models" | "tools";
}) {
  if (check.isPending) {
    return (
      <span className={styles.state}>
        <Dot state="running" silent />
        Checking
      </span>
    );
  }
  if (!check.data) return <span className={styles.state}>Not checked</span>;
  const { reached, status } = check.data;
  const has = check.data[listed] ?? [];
  return (
    <span className={styles.state}>
      {reached && has.length > 0 ? (
        <i className={styles.well} aria-hidden />
      ) : (
        <Dot state="failed" silent />
      )}
      {!reached
        ? "Not reached"
        : has.length === 0
          ? status && status !== 200
            ? `HTTP ${status}`
            : `No ${listed}`
          : has.length === 1
            ? `1 ${listed.slice(0, -1)}`
            : `${has.length} ${listed}`}
    </span>
  );
}
