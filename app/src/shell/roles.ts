import type { Role } from "../client/api.ts";

export function roleName(role: Role): string {
  return role === "editor" ? "Editor" : "Member";
}
