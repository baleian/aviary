import { useState } from "react";
import { api } from "../../api/client.ts";
import { ALLOWS, PERMISSIONS, ROLE_NOTES } from "../../api/project.ts";
import { rolesQuery, useMe, useRoles } from "../../api/queries.ts";
import type { Me, Permission, Role } from "../../api/types.ts";
import { plural } from "../../lib/format.ts";
import { useTitle } from "../../lib/title.ts";
import { queryClient } from "../../query.ts";
import { Failed } from "../../shell/ProjectFrame.tsx";
import { Wait } from "../../shell/Signed.tsx";
import { RoleBadge } from "../../ui/Avatar.tsx";
import { Check } from "../../ui/fields.tsx";
import { Time } from "../../ui/Time.tsx";
import { oops, toast } from "../../ui/toast.ts";
import { person } from "../../ui/who.ts";

// changed returns the permissions that a role's draft adds or removes.
function changed(role: Role, draft: Permission[]): Permission[] {
  return PERMISSIONS.filter(
    (permission) =>
      draft.includes(permission) !== role.permissions.includes(permission),
  );
}

// Matrix shows what each role may do. The boxes are ticked and cleared, and
// saved together.
function Matrix({ roles, me }: { roles: Role[]; me: Me }) {
  // The unsaved permissions, by role.
  const [draft, setDraft] = useState<Record<string, Permission[]>>({});
  const [saving, setSaving] = useState(false);
  const drafted = (role: Role) => draft[role.name] ?? role.permissions;
  const count = roles.reduce(
    (total, role) => total + changed(role, drafted(role)).length,
    0,
  );
  const newest = roles.reduce<Role | undefined>(
    (latest, role) =>
      !latest || (role.updated_at ?? "") > (latest.updated_at ?? "")
        ? role
        : latest,
    undefined,
  );

  function tick(role: Role, permission: Permission, on: boolean) {
    const set = new Set(drafted(role));
    if (on) set.add(permission);
    else set.delete(permission);
    // Controlling every session includes seeing every session.
    if (set.has("sessions.control_all")) set.add("sessions.view_all");
    const next = PERMISSIONS.filter((each) => set.has(each));
    setDraft({ ...draft, [role.name]: next });
  }

  async function save() {
    setSaving(true);
    try {
      for (const role of roles) {
        if (!changed(role, drafted(role)).length) continue;
        await api.put("/v1/roles/" + role.name, {
          permissions: drafted(role),
        });
      }
      await queryClient.invalidateQueries({ queryKey: rolesQuery.queryKey });
      setDraft({});
      toast("Roles saved", "ok");
    } catch (error) {
      oops(error);
    }
    setSaving(false);
  }

  return (
    <div className="card">
      <div className="tb-h">
        {count ? (
          <span className="dirty">{plural(count, "unsaved change")}</span>
        ) : (
          newest?.updated_by &&
          newest.updated_at && (
            <span className="sub">
              Last changed <Time value={newest.updated_at} /> by{" "}
              {person(me, [], newest.updated_by).name}
            </span>
          )
        )}
        <div className="end">
          <button
            className="btn grey"
            type="button"
            disabled={!count || saving}
            onClick={() => setDraft({})}
          >
            Discard
          </button>
          <button
            className="btn pri"
            type="button"
            disabled={!count || saving}
            onClick={() => void save()}
          >
            Save changes
          </button>
        </div>
      </div>
      <table className="tb mx">
        <thead>
          <tr>
            <th>Role</th>
            {PERMISSIONS.map((permission) => (
              <th key={permission}>
                <b>{ALLOWS[permission]}</b>
                <code>{permission}</code>
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {roles.map((role) => (
            <tr key={role.name}>
              <td>
                <RoleBadge role={role.name} />
                <small>{ROLE_NOTES[role.name] ?? ""}</small>
              </td>
              {PERMISSIONS.map((permission) => {
                const held = drafted(role).includes(permission);
                const implied =
                  permission === "sessions.view_all" &&
                  drafted(role).includes("sessions.control_all");
                const differs = held !== role.permissions.includes(permission);
                return (
                  <td key={permission} className={differs ? "chg" : undefined}>
                    <Check
                      checked={held}
                      disabled={permission === "project.view" || implied}
                      aria-label={`${role.name}: ${ALLOWS[permission]}`}
                      onChange={(event) =>
                        tick(role, permission, event.target.checked)
                      }
                    />
                  </td>
                );
              })}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

// Roles is the screen of what each role allows, the same in every project.
export function Roles() {
  const me = useMe().data!;
  const roles = useRoles();
  useTitle("Roles", "Administration");
  if (roles.isPending) return <Wait />;
  if (roles.isError) return <Failed error={roles.error} />;
  return (
    <section className="page">
      <div className="wrap">
        <div className="pg-h">
          <div>
            <p className="over">Administration</p>
            <h1 className="h1">Roles</h1>
          </div>
        </div>
        <Matrix roles={roles.data} me={me} />
      </div>
    </section>
  );
}
