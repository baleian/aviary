import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useBlocker } from "@tanstack/react-router";
import { ChevronRight, X } from "lucide-react";
import { type ReactNode, useRef, useState } from "react";
import { type Agent, ApiError, type Check } from "../../client/api.ts";
import { Heading } from "../../shell/Heading.tsx";
import page from "../../shell/Page.module.css";
import { Button } from "../../ui/Button.tsx";
import { Confirm } from "../../ui/Confirm.tsx";
import { Dot } from "../../ui/Dot.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { IconButton } from "../../ui/IconButton.tsx";
import { Mark } from "../../ui/Mark.tsx";
import { outcome, type providerCheckQuery } from "./checks.ts";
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
  stored,
  check,
  save,
  remove,
  reread,
  toList,
  toOne,
  close,
  under,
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
  stored?: ReturnType<typeof providerCheckQuery>;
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
  // The links back from a form that is a page of its own, with what the
  // page is called there and what stands beside the fields. Else the form
  // is beside the list.
  under?: { links: ReactNode[]; title: string; aside?: ReactNode };
  // The agents that use what the form changes, whether that keeps it from
  // being deleted, and what deleting it does.
  users: Agent[];
  blocked: boolean;
  removing: string;
  // The fields, which say what is wrong with them once the person has
  // tried to keep them.
  children: (tried: boolean) => ReactNode;
}) {
  const cache = useQueryClient();
  const form = useRef<HTMLFormElement>(null);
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
    if (!valid) {
      requestAnimationFrame(() =>
        form.current
          ?.querySelector<HTMLElement>("[aria-invalid=true]")
          ?.focus(),
      );
      return;
    }
    setRefusal(undefined);
    try {
      if (check && listed && !anyway) {
        setDoing("checking");
        const check_ = await check();
        setChecked({ of: written, check: check_ });
        if (stored && !dirty) cache.setQueryData(stored.queryKey, check_);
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
    <section
      className={under ? `${page.page} ${styles.whole}` : styles.one}
      aria-label={title}
    >
      {under ? (
        <Heading under={under.links} title={under.title} />
      ) : (
        <header className={styles.head}>
          <h2 title={title}>{title}</h2>
          <span className={styles.tools}>
            <IconButton
              label="Close"
              glyph={X}
              onClick={() => void (close ?? toList)()}
            />
          </span>
        </header>
      )}
      <form
        ref={form}
        className={styles.form}
        noValidate
        onSubmit={(event) => {
          event.preventDefault();
          void run(asking, true);
        }}
      >
        <div className={styles.fields}>
          <div>
            {listed && stored && <Inventory listed={listed} stored={stored} />}
            {children(tried)}
          </div>
          {under?.aside && <aside>{under.aside}</aside>}
        </div>
        <footer className={styles.foot}>
          {found && (
            <p className={styles.found} role="status">
              <Dot state={found.well ? "well" : "failed"} silent />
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
          {blocked && (
            <p className={styles.blocked}>
              Agents use this {kind}. Give them another before you delete it.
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
              {under && (
                <Button tone="quiet" onClick={() => void (close ?? toList)()}>
                  Cancel
                </Button>
              )}
              {check && listed && (
                <Button
                  disabled={doing !== undefined}
                  onClick={() => void run(false, false)}
                >
                  {doing === "checking" && <Dot state="running" silent />}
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

// How many agents use something, for a line of a list, after the marks of a
// few of them.
export function Used({ agents }: { agents: Agent[] }) {
  return (
    <span className={styles.used}>
      {agents.length > 0 && (
        <span>
          {agents.slice(0, 4).map(({ id, name }) => (
            <Mark key={id} name={name} size={14} />
          ))}
        </span>
      )}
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
  check: {
    isPending: boolean;
    isError?: boolean;
    isFetching?: boolean;
    data?: Check;
  };
  listed: "models" | "tools";
}) {
  if (check.isPending || check.isFetching) {
    return (
      <span className={styles.state}>
        <Dot state="running" silent />
        Checking
      </span>
    );
  }
  if (check.isError)
    return (
      <span className={styles.state} data-well="false">
        Check failed
      </span>
    );
  if (!check.data) return <span className={styles.state}>Not checked</span>;
  const { reached, status } = check.data;
  const has = check.data[listed] ?? [];
  return (
    <span
      className={styles.state}
      data-well={reached && has.length > 0}
      title={check.data.reason ?? has.join(", ")}
    >
      <Dot state={reached && has.length > 0 ? "well" : "failed"} silent />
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
// The saved connection shares its check with the directory. A draft
// has its own check and must never update the saved connection's status.
function Inventory({
  stored,
  listed,
}: {
  stored: ReturnType<typeof providerCheckQuery>;
  listed: "models" | "tools";
}) {
  const check = useQuery(stored);
  if (!check.data || check.isError || check.isFetching)
    return (
      <div className={styles.inventory}>
        <Answers check={check} listed={listed} />
      </div>
    );
  const result = outcome(check.data, listed);
  if (!result.well)
    return (
      <div className={styles.inventory}>
        <span className={styles.found}>
          <Dot state="failed" silent />
          <span>
            {result.says}
            {result.said && <q>{result.said}</q>}
          </span>
        </span>
      </div>
    );
  return (
    <details className={styles.inventory}>
      <summary>
        <Dot state="well" silent />
        {result.says}
        <Icon glyph={ChevronRight} size={14} />
      </summary>
      <div>
        {check.data[listed]?.map((value) => (
          <code key={value}>{value}</code>
        ))}
      </div>
    </details>
  );
}
