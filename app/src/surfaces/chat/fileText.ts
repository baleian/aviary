// The text of a file as an editor has it, so that a file that is saved
// differs from the one that was read only where the person wrote: the
// ends of its lines and a mark at its beginning stay as they were.

// How much of the beginning of a file tells whether it is text, in bytes.
const told = 8192;

// The text that the bytes are, if they are text in UTF-8: bytes with a
// zero among the first of them are not. A mark of the byte order at the
// beginning stays in the text. Bytes that are not the whole file may end
// within a character, which is then left out.
export function textOf(bytes: ArrayBuffer, whole: boolean): string | undefined {
  if (new Uint8Array(bytes, 0, Math.min(bytes.byteLength, told)).includes(0)) {
    return undefined;
  }
  try {
    return new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(
      bytes,
      { stream: !whole },
    );
  } catch {
    return undefined;
  }
}

// What ends the lines of the text: a carriage return and a line feed if
// every line ends so, and else a line feed alone.
export function separatorOf(text: string): "\n" | "\r\n" {
  let feeds = 0;
  let pairs = 0;
  for (
    let at = text.indexOf("\n");
    at !== -1;
    at = text.indexOf("\n", at + 1)
  ) {
    feeds++;
    if (text.charCodeAt(at - 1) === 13) pairs++;
  }
  return feeds > 0 && feeds === pairs ? "\r\n" : "\n";
}

// The least that turns one text into another: what is between from and to
// of the old one becomes insert. Nothing, if the texts are the same.
export function changeOf(
  old: string,
  now: string,
): { from: number; to: number; insert: string } | undefined {
  if (old === now) return undefined;
  const most = Math.min(old.length, now.length);
  let from = 0;
  while (from < most && old.charCodeAt(from) === now.charCodeAt(from)) from++;
  let same = 0;
  while (
    same < most - from &&
    old.charCodeAt(old.length - 1 - same) ===
      now.charCodeAt(now.length - 1 - same)
  ) {
    same++;
  }
  return {
    from,
    to: old.length - same,
    insert: now.slice(from, now.length - same),
  };
}
