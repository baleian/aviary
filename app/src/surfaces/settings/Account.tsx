import { Link } from "@tanstack/react-router";
import { roleName } from "../../shell/roles.ts";
import {
  useMe,
  useSignIn,
  useSignOut,
  useSpaces,
} from "../../shell/queries.ts";
import { Avatar } from "../../ui/Avatar.tsx";
import { Button } from "../../ui/Button.tsx";
import { Group } from "../../shell/Page.tsx";
import styles from "./Account.module.css";
import { SettingsPage } from "./SettingsPage.tsx";

// Who is signed in, with which identity provider, a way to sign out, and
// the role of the person in each space.
export function Account() {
  const me = useMe();
  const spaces = useSpaces();
  const signIn = useSignIn();
  const signOut = useSignOut();
  const name = me.name ?? me.subject ?? "";
  return (
    <SettingsPage name="Account">
      <Group>
        <div className={styles.person}>
          <Avatar large name={name} />
          <div>
            <b>{name}</b>
            {me.issuer && <span>{host(me.issuer)}</span>}
          </div>
          {signIn.signedIn && <Button onClick={signOut}>Sign out</Button>}
        </div>
      </Group>
      {spaces.length > 0 && (
        <Group title="Spaces" label="Spaces">
          <ul className={styles.spaces}>
            {spaces.map((space) => (
              <li key={space.name}>
                <Link to="/s/$space/overview" params={{ space: space.name }}>
                  {space.name}
                </Link>
                <span>
                  {me.admin
                    ? "Administrator"
                    : space.role && roleName(space.role)}
                </span>
              </li>
            ))}
          </ul>
        </Group>
      )}
    </SettingsPage>
  );
}

// An identity provider is known by where it is.
function host(issuer: string): string {
  try {
    return new URL(issuer).host;
  } catch {
    return issuer;
  }
}
