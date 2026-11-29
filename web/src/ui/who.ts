import type { Me, Member } from "../api/types.ts";

// Who is how to show a person. A person that the web UI cannot name is not
// known and shows as anonymous.
export interface Who {
  name: string;
  known: boolean;
  // The user's ID, which picks the color.
  key?: string;
  title?: string;
}

// self returns how to show the signed-in caller.
export function self(me: Me): Who {
  const name = me.display_name || me.username || "You";
  return { name, known: true, key: me.id };
}

// person returns how to show the user with id. The API reports users by ID,
// and the web UI can name only the caller and the project's user members:
// not an administrator who is not a member, nor the users of a member group.
export function person(me: Me, members: Member[], id?: string): Who {
  if (!id) return { name: "Nobody", known: false };
  if (id === me.id) return self(me);
  const user = members.find((member) => member.user?.id === id)?.user;
  if (user) {
    return { name: user.display_name || user.username, known: true, key: id };
  }
  const short = "User " + id.slice(0, 8);
  return { name: short, known: false, key: id, title: "User " + id };
}

// nameOf returns a project member's name: the group's or the user's.
export function nameOf(member: Member): string {
  return (
    member.group || member.user?.display_name || member.user?.username || ""
  );
}
