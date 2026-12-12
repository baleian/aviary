import { useMe, useSignIn, useSignOut } from "../../shell/queries.ts";
import { Avatar } from "../../ui/Avatar.tsx";
import { Button } from "../../ui/Button.tsx";
import { Page } from "../../shell/Page.tsx";
import styles from "../../shell/Page.module.css";

// Who is signed in, with which identity provider, and a way to sign out.
export function Account() {
  const me = useMe();
  const signIn = useSignIn();
  const signOut = useSignOut();
  const name = me.name ?? me.subject ?? "";
  return (
    <Page title="Account">
      <div className={styles.row}>
        <div className={styles.person}>
          <Avatar name={name} />
          <div>
            <b>{name}</b>
            {me.issuer && <span>{host(me.issuer)}</span>}
          </div>
        </div>
        {signIn.signedIn && <Button onClick={signOut}>Sign out</Button>}
      </div>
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
