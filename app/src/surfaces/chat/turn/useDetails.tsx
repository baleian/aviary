import { useMemo, useState, type ReactNode } from "react";
import type { Excerpt, Item, Message, Turn } from "../../../client/api.ts";
import { Details } from "./Details.tsx";

export type FieldDetails = ReadonlyMap<string, ReactNode>;

export function detailNodes(fields?: FieldDetails) {
  return fields && Array.from(fields.values());
}

function slot(ref: Excerpt) {
  return ref.turn_id + ":" + ref.item + ":" + ref.field;
}

// Keep the full reply on the screen that followed it. Reopening the
// conversation starts with the saved previews.
export function useDetails(
  original: Turn,
  session: string,
  restoreInput?: boolean,
  onMessage?: (turn: Turn) => void,
) {
  const [live] = useState(
    original.state === "running" || original.state === "queued",
  );
  const [opened, setOpened] = useState(
    new Map<string, { ref: Excerpt; body: Partial<Item> | Message }>(),
  );
  const [failed, setFailed] = useState<ReadonlySet<Excerpt>>(new Set());
  const turn = useMemo(() => {
    if (!opened.size) return original;
    const result = { ...original, items: original.items?.slice() };
    result.excerpts = original.excerpts?.filter((ref) => {
      const entry = opened.get(slot(ref));
      if (
        !entry ||
        entry.ref.generation !== ref.generation ||
        (entry.ref.end !== ref.end &&
          !(live && ref.field === "text" && entry.ref.end < ref.end))
      )
        return true;
      const patch = entry.body;
      if (!ref.item) result.message = patch as Message;
      else if (result.items)
        result.items[ref.item - 1] = {
          ...result.items[ref.item - 1],
          ...patch,
        } as Item;
      return entry.ref.end !== ref.end;
    });
    return result;
  }, [original, opened, live]);
  const items = turn.items ?? [];
  const fields = new Map<Item, Map<string, ReactNode>>();
  const input: ReactNode[] = [],
    failures: ReactNode[] = [];
  const previews = new Set<Item>();
  const incomplete = new Set<Item>();
  const raw = new Map<number, Excerpt>();
  // The files of the calls, by what tells those that are not the same apart.
  const media = new Map<Item, string>();
  for (const ref of original.excerpts ?? []) {
    if (ref.field !== "content.data") continue;
    raw.set(ref.item, ref);
    const item = items[ref.item - 1];
    if (item?.type === "tool_call" && !failed.has(ref))
      media.set(item, ref.sha256 ?? slot(ref));
  }
  for (const ref of original.excerpts ?? []) {
    if (ref.field === "content.data") continue;
    const item = items[ref.item - 1];
    if (ref.item && !item) continue;
    const key = slot(ref);
    const previous = opened.get(key);
    const expanded =
      previous?.ref.generation === ref.generation &&
      previous.ref.end === ref.end;
    if (!expanded && (item?.type === "approval" || item?.type === "surface"))
      incomplete.add(item);
    if (!expanded && item && ref.field === "text") previews.add(item);
    const bytes = raw.get(ref.item);
    const auto =
      (live &&
        ref.field === "text" &&
        (item?.type === "message" || item?.type === "thought")) ||
      (restoreInput && !item && ref.field === "message") ||
      ref.media ||
      item?.type === "surface" ||
      (ref.field === "content" &&
        (!!bytes || item?.type === "message" || item?.type === "thought"));
    if (expanded && auto) continue;
    const detail = (
      <Details
        key={key + ":" + ref.generation + ":" + ref.end}
        prefix={
          previous &&
          previous.ref.generation === ref.generation &&
          previous.ref.end < ref.end &&
          "text" in previous.body
            ? { text: previous.body.text ?? "", end: previous.ref.end }
            : undefined
        }
        session={session}
        item={item}
        source={ref}
        bytes={bytes}
        automatic={auto}
        onFailed={
          bytes && (() => setFailed((others) => new Set([...others, bytes])))
        }
        expanded={expanded}
        show={(body) => {
          setOpened((previous) => {
            const next = new Map(previous);
            if (body) next.set(key, { ref, body });
            else next.delete(key);
            return next;
          });
          if (!ref.item && body)
            onMessage?.({ ...turn, message: body as Message });
        }}
      />
    );
    if (item) {
      const parts = fields.get(item) ?? new Map<string, ReactNode>();
      parts.set(ref.field, detail);
      fields.set(item, parts);
    } else if (ref.field === "message") input.push(detail);
    else failures.push(detail);
  }
  return { turn, live, fields, media, previews, incomplete, input, failures };
}
