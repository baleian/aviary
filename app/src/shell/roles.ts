import type { Me, Role, Space } from "../client/api.ts";

export function roleName(role: Role): string {
  return role === "editor" ? "Editor" : "Member";
}

// Whether the caller registers and changes what the space has, and checks
// it: its editors, and administrators. Its members read it.
export function editsIn(me: Me, space: Space): boolean {
  return me.admin || space.role === "editor";
}
