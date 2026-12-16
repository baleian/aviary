import { Link } from "@tanstack/react-router";
import { ChevronRight, Layers3 } from "lucide-react";
import { Icon } from "../../ui/Icon.tsx";
import { roleName } from "../../shell/roles.ts";
import {
  useMe,
  useSignIn,
  useSignOut,
  useSpaces,
} from "../../shell/queries.ts";
import { Avatar } from "../../ui/Avatar.tsx";
import { Button } from "../../ui/Button.tsx";
import { Page } from "../../shell/Page.tsx";
import styles from "../../shell/Page.module.css";

// Who is signed in, with which identity provider, and a way to sign out.
export function Account() {
  const me = useMe();
  const spaces = useSpaces();
  const signIn = useSignIn();
  const signOut = useSignOut();
  const name = me.name ?? me.subject ?? "";
  return (
    <Page title="Account" subtitle="Your sign-in and access to spaces.">
      <div className={styles.profile}>
        <div className={styles.person}>
          <Avatar name={name} />
          <div>
            <b>{name}</b>
            {me.issuer && <span>{host(me.issuer)}</span>}
          </div>
        </div>
        {signIn.signedIn && <Button onClick={signOut}>Sign out</Button>}
      </div>
      {spaces.length > 0 && (
        <>
          <h2>Space access</h2>
          <div className={styles.group}>
            {spaces.map((space) => (
              <Link
                key={space.name}
                to="/s/$space/overview"
                params={{ space: space.name }}
              >
                <Icon glyph={Layers3} />
                {space.name}
                <span>
                  {me.admin
                    ? "Administrator"
                    : space.role && roleName(space.role)}
                </span>
                <Icon glyph={ChevronRight} size={15} />
              </Link>
            ))}
          </div>
        </>
      )}
    </Page>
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
