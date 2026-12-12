// Whether any of the texts has what is sought in it, whatever the case.
export function finds(
  sought: string,
  texts: readonly (string | undefined)[],
): boolean {
  return texts.join("\n").toLowerCase().includes(sought.trim().toLowerCase());
}

// A list of a few needs nothing to find one of it with.
export const few = 7;
