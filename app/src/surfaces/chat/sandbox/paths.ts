// The paths of a session's workspace, from its top: "" is the workspace
// itself, and "docs/notes.md" a file in its directory docs.

// The name of what is at the path.
export const nameOf = (path: string) => path.slice(path.lastIndexOf("/") + 1);

// The directory that holds what is at the path.
export const above = (path: string) =>
  path.slice(0, Math.max(path.lastIndexOf("/"), 0));

// The path of what a directory holds under the path.
export const under = (directory: string, path: string) =>
  directory === "" ? path : `${directory}/${path}`;

// Whether the path is the other, or under it.
export const within = (path: string, other: string) =>
  path === other || path.startsWith(`${other}/`);
