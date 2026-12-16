import type { Me, Role, Session, Space } from "../client/api.ts";

export function roleName(role: Role): string {
  return role === "editor" ? "Editor" : "Member";
}

export function owns(me: Me, session: Session): boolean {
  return (
    !!session.owner &&
    session.owner.subject === me.subject &&
    session.owner.issuer === me.issuer
  );
}

// Whether the caller acts in the session: sends it messages, answers and
// stops its turns, and runs commands in its sandbox. Where callers sign in,
// the session's owner and administrators do.
export function actsIn(me: Me, session: Session): boolean {
  return me.kind === "anyone" || me.admin || owns(me, session);
}

// Whether the caller registers and changes what the space has, and checks
// it: its editors, and administrators. Its members read it.
export function editsIn(me: Me, space: Space): boolean {
  return me.admin || space.role === "editor";
}
