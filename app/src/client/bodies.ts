import type { Block, Body, Excerpt, Item, ItemPage } from "./api.ts";

// The steps of the place of a long value: the field that has it, and where in
// that it is.
export function stepsOf({ at }: Body): string[] {
  return at
    .split("/")
    .slice(1)
    .map((step) => step.replaceAll("~1", "/").replaceAll("~0", "~"));
}

export const fieldOf = (ref: Body) => stepsOf(ref)[0]!;

// Whether the message of the turn is longer than what the turn has of it.
export const cutsInput = ({ excerpts }: Pick<ItemPage, "excerpts">) =>
  !!excerpts?.some((ref) => ref.item === 0 && fieldOf(ref) === "message");

// The path at which the text of a long value is read, of what is at the base.
// With file, that is the bytes that the text is the base64 of.
export function bodyPath(base: string, { body, end }: Body, file = false) {
  const query = `end=${end}${file ? "&decode=base64" : ""}`;
  return `${base}/bodies/${encodeURIComponent(body)}?${query}`;
}

// The value of a field with the texts of its long values in their places. What
// is inside of another comes after it.
export function spliced(
  value: unknown,
  refs: readonly Body[],
  texts: readonly string[],
): unknown {
  return refs.reduce(
    (whole, ref, nth) =>
      put(whole, stepsOf(ref).slice(1), (old) =>
        ref.json
          ? (JSON.parse(texts[nth]!, exact) as unknown)
          : (ref.appends ? String(old) : "") + texts[nth]!,
      ),
    value,
  );
}

function put(
  value: unknown,
  [step, ...rest]: string[],
  make: (old: unknown) => unknown,
): unknown {
  if (step === undefined) return make(value);
  if (Array.isArray(value)) {
    const at = Number(step);
    if (!(at in value)) throw new Error("A long value has no place.");
    return value.with(at, put(value[at], rest, make));
  }
  if (typeof value !== "object" || value === null)
    throw new Error("A long value has no place.");
  const members = value as Record<string, unknown>;
  return { ...members, [step]: put(members[step], rest, make) };
}

// An integer that a number here would round is a text, as the server has it.
function exact(_name: string, value: unknown, given?: { source?: string }) {
  return typeof value === "number" &&
    !Number.isSafeInteger(value) &&
    /^-?\d{16,}$/.test(given?.source ?? "")
    ? given!.source
    : value;
}

// The page with the address of each file in the contents of its items. What
// else is long is left among the excerpts. after is how many items come before
// the page.
export function addressed<T extends Pick<ItemPage, "items" | "excerpts">>(
  page: T,
  base: string,
  after = 0,
): T {
  if (!page.excerpts?.length || !page.items) return page;
  const items = page.items.slice();
  const excerpts = page.excerpts.filter((ref) => {
    const [field, nth, ...path] = stepsOf(ref);
    const index = ref.item - after - 1;
    const item = items[index] as (Item & { content?: Block[] }) | undefined;
    const at = Number(nth);
    const block = field === "content" ? item?.content?.[at] : undefined;
    const file = block && filed(block, ref, path.join("/"), base);
    if (!file) return true;
    items[index] = { ...item, content: item!.content!.with(at, file) } as Item;
    return false;
  });
  return { ...page, items, excerpts };
}

// The block with the address of its file, if that is the long value at the
// place.
function filed(
  block: Block,
  ref: Body,
  place: string,
  base: string,
): Block | undefined {
  const { type, uri, resource } = block;
  const media = type === "image" || type === "audio";
  const encoded =
    (media && place === "data") ||
    (type === "resource" && place === "resource/blob") ||
    // An address can have all of the file in it.
    (place === "uri" && !!ref.appends);
  if (!encoded && !(type === "resource" && place === "resource/text"))
    return undefined;
  return {
    ...block,
    data: undefined,
    ...(place === "uri" && {
      uri: undefined,
      mimeType: /^data:([^;,]+)/.exec(uri ?? "")?.[1] ?? block.mimeType,
    }),
    ...(resource && {
      resource: { ...resource, text: undefined, blob: undefined },
    }),
    url: ref.dropped ? undefined : bodyPath(base, ref, encoded),
    // The end of the text can stand for a byte or two less.
    size: encoded ? Math.floor((ref.end * 3) / 4) : ref.end,
    digest: ref.sha256,
    dropped: ref.dropped,
  };
}

// The long values that an event names for the item of the turn.
export function excerptsOf(
  bodies: unknown,
  turn: string,
  item: number,
): Excerpt[] {
  return ((bodies ?? []) as Body[]).map((body) => ({
    ...body,
    turn_id: turn,
    item,
  }));
}
