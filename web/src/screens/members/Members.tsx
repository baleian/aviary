import { useState } from "react";
import { api } from "../../api/client.ts";
import {
  keys,
  mine,
  type ProjectContext,
  ROLE_NOTES,
  ROLES,
  summary,
} from "../../api/project.ts";
import { useMe } from "../../api/queries.ts";
import type { Me, Member } from "../../api/types.ts";
import { initials, label, plural } from "../../lib/format.ts";
import { useTitle } from "../../lib/title.ts";
import { queryClient } from "../../query.ts";
import { useProject } from "../../shell/project.ts";
import { AdminBadge, Avatar, RoleBadge } from "../../ui/Avatar.tsx";
import { Empty } from "../../ui/Blank.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { Menu, MenuItem } from "../../ui/Menu.tsx";
import { oops } from "../../ui/toast.ts";
import { nameOf, person } from "../../ui/who.ts";
import { Find, Head, None } from "../connections/parts.tsx";
import { AddMember, CustomPermissions, RemoveMember } from "./dialogs.tsx";

// Lists longer than this get a search box.
const SEARCHED = 4;

// The dialog that is open on the screen, and for what.
type Doing = { add: true } | { custom: Member } | { remove: Member } | null;

// Yours shows the caller's own access to the project.
function Yours({ context, me }: { context: ProjectContext; me: Me }) {
  if (me.admin) {
    return (
      <div className="card yours">
        <span
          className="av lg"
          style={{ background: "var(--badge)", color: "var(--canary)" }}
        >
          <Icon name="shield" className="lg" />
        </span>
        <div className="tx">
          <b>You are an administrator</b>
          <p>
            {me.id
              ? "You can do everything in every project."
              : "Without sign-in, everyone is. Members and roles do not apply."}
          </p>
        </div>
        <AdminBadge text="Administrator" />
      </div>
    );
  }
  const roles = new Set(mine(me, context.members).map((member) => member.role));
  return (
    <div className="card yours">
      <Avatar who={person(me, context.members, me.id)} size="lg" />
      <div className="tx">
        <b>Your access</b>
        <p>{summary(context.permissions)}</p>
      </div>
      <div style={{ display: "flex", gap: "6px" }}>
        {[...roles].map((role) => (
          <RoleBadge key={role} role={role} />
        ))}
      </div>
    </div>
  );
}

function MemberRow({
  context,
  me,
  member,
  onDo,
}: {
  context: ProjectContext;
  me: Me;
  member: Member;
  onDo: (doing: Doing) => void;
}) {
  const { members, roles } = context;
  const user = member.user;
  const permissions =
    member.role === "custom"
      ? (member.permissions ?? [])
      : (roles.find((role) => role.name === member.role)?.permissions ?? []);

  async function setRole(role: string) {
    try {
      await api.put("/v1/members/" + member.id, { role });
      await queryClient.invalidateQueries({
        queryKey: keys.members(context.project.id),
      });
    } catch (error) {
      oops(error);
    }
  }

  let face, who, kind;
  if (member.group) {
    const included = (me.groups ?? []).includes(member.group);
    face = (
      <span className="av grp lg">
        <Icon name="users" className="lg" />
      </span>
    );
    who = (
      <>
        <b className="mono" style={{ fontSize: "13.5px" }}>
          {member.group}
          {included && <span className="you">includes you</span>}
        </b>
        <small>Group</small>
      </>
    );
    kind = ["users", "Group"] as const;
  } else if (user?.id) {
    face = <Avatar who={person(me, members, user.id)} size="lg" />;
    who = (
      <>
        <b>
          {user.display_name || user.username}
          {user.id === me.id && <span className="you">you</span>}
        </b>
        <small>{user.username}</small>
      </>
    );
    kind = ["user", "User"] as const;
  } else {
    const username = user?.username ?? "";
    face = (
      <span className="av wait lg">{initials(username)[0].toLowerCase()}</span>
    );
    who = (
      <>
        <b>{username}</b>
        <small>Not signed in yet</small>
      </>
    );
    kind = ["clock", "Awaited"] as const;
  }

  return (
    <tr>
      <td>
        <div className="who">
          {face}
          <div>{who}</div>
        </div>
      </td>
      <td>
        <span className="kind">
          <Icon name={kind[0]} />
          {kind[1]}
        </span>
      </td>
      <td>
        {me.admin ? (
          <Menu
            button={(props) => (
              <button
                className="rsel"
                type="button"
                title="Change the role"
                {...props}
              >
                <RoleBadge role={member.role} />
                <Icon name="down" />
              </button>
            )}
          >
            <small className="h">Role of {nameOf(member)}</small>
            {ROLES.map((name) => (
              <MenuItem
                key={name}
                lead={<RoleBadge role={name} />}
                text=""
                small={ROLE_NOTES[name]}
                on={member.role === name}
                onClick={() => void setRole(name)}
              />
            ))}
            <hr />
            <MenuItem
              lead={<RoleBadge role="custom" />}
              text=""
              small="Custom permissions…"
              on={member.role === "custom"}
              onClick={() => onDo({ custom: member })}
            />
          </Menu>
        ) : (
          <RoleBadge role={member.role} />
        )}
      </td>
      <td className="can">
        {member.role === "custom"
          ? permissions.map((permission) => (
              <span key={permission} className="tag b">
                {permission}
              </span>
            ))
          : summary(permissions)}
      </td>
      <td>
        {me.admin && (
          <Menu
            align="right"
            button={(props) => (
              <button className="ib" type="button" title="More" {...props}>
                <Icon name="dots" className="lg" />
              </button>
            )}
          >
            <MenuItem
              glyph="set"
              text="Custom permissions…"
              onClick={() => onDo({ custom: member })}
            />
            <hr />
            <MenuItem
              glyph="trash"
              text="Remove from the project"
              danger
              onClick={() => onDo({ remove: member })}
            />
          </Menu>
        )}
      </td>
    </tr>
  );
}

// Members is the screen of a project's members, and of what each may do.
export function Members() {
  const context = useProject();
  const me = useMe().data!;
  const { project, members } = context;
  const [filter, setFilter] = useState("");
  const [doing, setDoing] = useState<Doing>(null);
  useTitle("Members", label(project));

  const sought = filter.trim().toLowerCase();
  const shown = members.filter(
    (member) =>
      !sought ||
      [
        member.group,
        member.user?.display_name,
        member.user?.username,
        member.role,
      ].some((text) => text?.toLowerCase().includes(sought)),
  );

  return (
    <section className="page">
      <div className="wrap">
        <Head
          over={label(project)}
          title="Members"
          action={
            me.admin && (
              <button
                className="btn pri"
                type="button"
                onClick={() => setDoing({ add: true })}
              >
                <Icon name="plus" />
                Add member
              </button>
            )
          }
        />
        <Yours context={context} me={me} />

        <div className="card">
          {members.length ? (
            <>
              <div className="tb-h">
                {members.length > SEARCHED && (
                  <Find
                    value={filter}
                    onChange={setFilter}
                    placeholder="Find a member"
                  />
                )}
                <span className="end sub">
                  {plural(members.length, "member")}
                </span>
              </div>
              <table className="tb">
                <thead>
                  <tr>
                    <th style={{ width: "30%" }}>Member</th>
                    <th style={{ width: "13%" }}>Kind</th>
                    <th style={{ width: "17%" }}>Role</th>
                    <th>What they may do</th>
                    <th style={{ width: "48px" }} />
                  </tr>
                </thead>
                <tbody>
                  {shown.map((member) => (
                    <MemberRow
                      key={member.id}
                      context={context}
                      me={me}
                      member={member}
                      onDo={setDoing}
                    />
                  ))}
                  {!shown.length && (
                    <tr>
                      <td colSpan={5}>
                        <None sought={filter} what="member" />
                      </td>
                    </tr>
                  )}
                </tbody>
              </table>
            </>
          ) : (
            <Empty glyph="users" title="No members yet" />
          )}
          {!me.admin && (
            <div className="tb-f">
              <Icon name="info" />
              Only administrators can change members.
            </div>
          )}
        </div>
      </div>

      {doing && "add" in doing && (
        <AddMember context={context} onClose={() => setDoing(null)} />
      )}
      {doing && "custom" in doing && (
        <CustomPermissions
          context={context}
          member={doing.custom}
          onClose={() => setDoing(null)}
        />
      )}
      {doing && "remove" in doing && (
        <RemoveMember
          context={context}
          member={doing.remove}
          onClose={() => setDoing(null)}
        />
      )}
    </section>
  );
}
