// The path in a workspace that an address in a file of it names, as
// "../charts/a.png" in "docs/notes.md" names "charts/a.png": or nothing,
// if the address is of another place, leaves the workspace, or names no
// path.
export function beside(file: string, address: string): string | undefined {
  if (/^([a-z][a-z0-9+.-]*:|\/\/|#)/i.test(address)) return undefined;
  let path = address.split(/[?#]/)[0]!;
  if (!path) return undefined;
  try {
    path = decodeURIComponent(path);
  } catch {
    // The address is taken as it is written.
  }
  // An address that begins with a slash is from the top of the workspace.
  const names = path.startsWith("/")
    ? []
    : file.split("/").slice(0, -1).filter(Boolean);
  for (const name of path.split("/")) {
    if (name === "" || name === ".") continue;
    if (name !== "..") names.push(name);
    else if (names.length === 0) return undefined;
    else names.pop();
  }
  return names.join("/") || undefined;
}
