import type { Me, Role, Session } from "../client/api.ts";

export function roleName(role: Role): string {
  return role === "editor" ? "Editor" : "Member";
}

// Whether the caller acts in the session: sends it messages, answers and
// stops its turns, and runs commands in its sandbox. Where callers sign in,
// the session's owner and administrators do.
export function actsIn(me: Me, session: Session): boolean {
  return (
    me.kind === "anyone" || me.admin || session.owner?.subject === me.subject
  );
}
