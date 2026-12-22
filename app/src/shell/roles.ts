import type { Me, Person, Role, Session, Space } from "../client/api.ts";

export function roleName(role: Role): string {
  return role === "editor" ? "Editor" : "Member";
}

export function isMe(me: Me, person: Person): boolean {
  return person.issuer === me.issuer && person.subject === me.subject;
}

export function owns(me: Me, session: Session): boolean {
  return !!session.owner && isMe(me, session.owner);
}

export function actsIn(me: Me, session: Session): boolean {
  return session.owner ? owns(me, session) : me.kind === "anyone";
}

export function manages(me: Me, session: Session): boolean {
  return me.admin || actsIn(me, session);
}

// Whether the caller registers and changes what the space has, and checks
// it: its editors, and administrators. Its members read it.
export function editsIn(me: Me, space: Space): boolean {
  return me.admin || space.role === "editor";
}
