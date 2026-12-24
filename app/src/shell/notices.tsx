import {
  type ErrorComponentProps,
  Link,
  useRouter,
} from "@tanstack/react-router";
import { useState } from "react";
import { SignedOut, SignInError } from "../client/signin.ts";
import { Button } from "../ui/Button.tsx";
import { looks } from "../ui/looks.ts";
import { said } from "../ui/said.ts";
import { Wordmark } from "../ui/Logo.tsx";
import { Mark } from "../ui/Mark.tsx";
import { Notice } from "./Notice.tsx";
import notice from "./Notice.module.css";
import { useSignIn } from "./queries.ts";
import frame from "./Window.module.css";

// What the window says where an address has nothing to show.

// What a sheet says while the window waits for what it is about to show:
// the name of what it waits for.
export function Waiting({ title = "Loading" }: { title?: string }) {
  return (
    <Notice>
      <p className={notice.waiting} role="status">
        <Mark busy size={18} />
        {title}
      </p>
    </Notice>
  );
}

// The window waits before it opens. Its mark is where the page has it until
// the app draws.
function Opening({ title }: { title: string }) {
  return (
    <div className={notice.opening}>
      <img src="/favicon.svg" width={60} height={60} alt="" />
      <p role="status">{title}</p>
    </div>
  );
}

// The window waits for the server, before it knows whom it opens for.
export function Connecting() {
  return <Opening title="Connecting to the server" />;
}

// The window waits for the server to take the sign-in of the person whom
// the identity provider sent back.
export function SigningIn() {
  return <Opening title="Signing in" />;
}

// What could not be read, why, and a way to read it again.
export function Failure({ title, error }: { title: string; error: unknown }) {
  const router = useRouter();
  return (
    <Notice title={title}>
      <p>{said(error)}</p>
      <Button onClick={() => router.invalidate()}>Try again</Button>
    </Notice>
  );
}

// The window did not open: the person signed out, could not sign in, or
// the server was not reached.
export function NotOpened({ error }: ErrorComponentProps) {
  const signIn = useSignIn();
  // Why the person could not go to the identity provider to sign in again.
  const [stopped, setStopped] = useState<unknown>();
  const failed = stopped ?? error;
  return (
    <div className={frame.window}>
      <span className={notice.name}>
        <Wordmark height={30} />
      </span>
      {failed instanceof SignedOut ? (
        <Notice title="Signed out" empty>
          <Button
            tone="primary"
            onClick={() => signIn.begin("/", true).catch(setStopped)}
          >
            Sign in
          </Button>
        </Notice>
      ) : (
        <Failure
          title={
            failed instanceof SignInError
              ? "Could not sign in"
              : "Could not reach the server"
          }
          error={failed}
        />
      )}
    </div>
  );
}

// The identity provider sent the person back, but not signed in.
export function NotSignedIn({ error }: ErrorComponentProps) {
  const router = useRouter();
  return (
    <div className={frame.window}>
      <span className={notice.name}>
        <Wordmark height={30} />
      </span>
      <Notice title="Could not sign in">
        <p>{said(error)}</p>
        <Button onClick={() => router.navigate({ to: "/" })}>Try again</Button>
      </Notice>
    </div>
  );
}

export function NoSpaces() {
  return (
    <Notice title="No spaces" empty>
      <p>You have no role in a space on this server.</p>
    </Notice>
  );
}

export function NoSuchSpace() {
  return (
    <Notice title="No such space" empty>
      <p>It does not exist, or you have no role in it.</p>
      <Link to="/" {...looks()}>
        Go to your space
      </Link>
    </Notice>
  );
}

export function NoSuchPage() {
  return (
    <Notice title="Page not found" empty>
      <p>Nothing is at this address.</p>
      <Link to="/" {...looks()}>
        Go to your space
      </Link>
    </Notice>
  );
}
