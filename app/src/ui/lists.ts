// Whether any of the texts has what is sought in it, whatever the case.
export function finds(
  sought: string,
  texts: readonly (string | undefined)[],
): boolean {
  return texts.join("\n").toLowerCase().includes(sought.trim().toLowerCase());
}

// A list of a few needs nothing to find one of it with.
export const few = 7;

const names = new Intl.Collator(undefined, {
  sensitivity: "base",
  numeric: true,
});

// The order of a list by the names in it, as a person reads them.
export function byName(
  a: { id: string; name: string },
  b: { id: string; name: string },
): number {
  return names.compare(a.name, b.name) || a.id.localeCompare(b.id);
}
