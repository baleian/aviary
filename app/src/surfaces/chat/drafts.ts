import { sendFailure, type Sent } from "../../client/a2a.ts";
import type { Uploaded } from "../../client/api.ts";
import type { Store } from "../../platform/platform.ts";

export interface Attached {
  key: number;
  file: File;
  // Ends the upload, which goes on for as long as the server has no room.
  stop: () => void;
  kept?: Uploaded;
  refused?: string;
}

interface Notice {
  recipient?: string;
  message: string;
}

interface Written {
  text: string;
  recipient?: string;
  notice?: Notice;
  earlier?: Notice;
}

interface Input extends Written {
  attached: Attached[];
  pending?: number;
}

function read(store: Store, key: string): Written {
  const saved = store.read(key);
  if (saved) {
    try {
      const value = JSON.parse(saved) as Written;
      if (
        typeof value?.text === "string" &&
        (!value.notice || typeof value.notice.message === "string") &&
        (!value.earlier || typeof value.earlier.message === "string")
      )
        return value;
    } catch {
      // Ignore an unreadable draft.
    }
  }
  return { text: "" };
}

export interface Draft {
  read: () => Input;
  subscribe: (listener: () => void) => () => void;
  update: (change: (now: Input) => Input) => void;
  send: (submit: (message: Sent) => Promise<void>) => Promise<void>;
  // The composer is gone. Its files go too, unless it can come back to them.
  leave: () => void;
}

// A send belongs to the tab. While it awaits a response, a returning
// composer must see the same draft, including any edits since the send.
export function draftsFor(store: Store) {
  const sending = new Map<string, Draft>();
  return (name: string): Draft => {
    const active = sending.get(name);
    if (active) return active;

    const key = `aviary.composer.${name}`;
    let input: Input = { ...read(store, key), attached: [] };
    const listeners = new Set<() => void>();
    let sequence = 0;
    let lastAlert = 0;
    let outstanding = 0;

    function replace(next: Input) {
      const { text, recipient, notice, earlier } = next;
      for (const one of input.attached)
        if (!next.attached.some(({ key }) => key === one.key)) one.stop();
      if (
        text !== input.text ||
        recipient !== input.recipient ||
        notice !== input.notice ||
        earlier !== input.earlier
      ) {
        const saved =
          text || notice
            ? JSON.stringify({ text, recipient, notice, earlier })
            : null;
        store.write(key, saved);
      }
      input = next;
      for (const listener of listeners) listener();
    }

    const draft: Draft = {
      read: () => input,
      subscribe(listener) {
        listeners.add(listener);
        return () => void listeners.delete(listener);
      },
      update: (change) => replace(change(input)),
      async send(submit) {
        const { text, attached, recipient } = input;
        const files = attached.flatMap((one) => one.kept ?? []);
        const id = ++sequence;
        outstanding++;
        sending.set(name, draft);
        replace({ text: "", attached: [], recipient, pending: id });
        try {
          await submit({ text: text.trim(), files });
        } catch (error) {
          const failure = { recipient, message: sendFailure(error) };
          // Editing or sending again revokes the right to restore. The
          // preceding failure has its own slot, regardless of reply order.
          if (input.pending === id) {
            replace({
              text,
              attached,
              recipient,
              notice: failure,
              earlier: input.earlier,
            });
          } else if (id >= sequence - 1 && id > lastAlert) {
            lastAlert = id;
            replace({ ...input, earlier: failure });
          }
        } finally {
          if (--outstanding === 0) sending.delete(name);
          if (listeners.size === 0) draft.leave();
        }
      },
      leave() {
        if (outstanding === 0) replace({ ...input, attached: [] });
      },
    };
    return draft;
  };
}
