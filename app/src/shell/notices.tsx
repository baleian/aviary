import { type ErrorComponentProps, useRouter } from "@tanstack/react-router";
import { useState } from "react";
import { SignedOut, SignInError } from "../client/signin.ts";
import { Button } from "../ui/Button.tsx";
import { Dot } from "../ui/Dot.tsx";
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
        <span aria-hidden>
          <Dot state="running" />
        </span>
        {title}
      </p>
    </Notice>
  );
}

// The window waits for the server, before it knows whom it opens for.
export function Connecting() {
  return (
    <div className={frame.window}>
      <Waiting title="Connecting to the server" />
    </div>
  );
}

// The window waits for the server to take the sign-in of the person whom
// the identity provider sent back.
export function SigningIn() {
  return (
    <div className={frame.window}>
      <Waiting title="Signing in" />
    </div>
  );
}

// What could not be read, why, and a way to read it again.
export function Failure({ title, error }: { title: string; error: unknown }) {
  const router = useRouter();
  return (
    <Notice title={title}>
      <p>{error instanceof Error ? error.message : String(error)}</p>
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
      {failed instanceof SignedOut ? (
        <Notice title="Signed out">
          <Button onClick={() => signIn.begin("/", true).catch(setStopped)}>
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
      <Notice title="Could not sign in">
        <p>{error instanceof Error ? error.message : String(error)}</p>
        <Button onClick={() => router.navigate({ to: "/" })}>Try again</Button>
      </Notice>
    </div>
  );
}

export function NoSpaces() {
  return (
    <Notice title="No spaces">
      <p>You have no role in a space on this server.</p>
    </Notice>
  );
}

export function NoSuchSpace() {
  return (
    <Notice title="No such space">
      <p>It does not exist, or you have no role in it.</p>
    </Notice>
  );
}

export function NoSuchPage() {
  return <Notice title="Page not found" />;
}
