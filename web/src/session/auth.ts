import { useSyncExternalStore } from "react";
import { authorize, onUnauthenticated, renewWith } from "../api/client.ts";
import { reach } from "../api/http.ts";
import { prefs } from "../lib/prefs.ts";
import { queryClient } from "../query.ts";
import type { Issuer } from "./issuer.ts";
import { readSettings } from "./settings.ts";

// The installation's OpenID Connect issuer signs callers in, if it names
// one. With the mock backend, the mock's accounts sign in instead: an
// account's token is its name, stored under KEY.
const KEY = "mock.token";

// The sign-in screen, where the issuer sends the browser back.
const RETURN = "/signin";

let signedIn = false;
// Changes when the caller does, and not when the caller's token is renewed.
let caller = 0;
let issuer: Issuer | undefined;
// Why the last sign-in failed, or "".
let failure = "";
// When the issuer signed the caller in, in ms.
let entered = 0;
const listeners = new Set<() => void>();

// How long after a sign-in a rejected token counts as never accepted, in ms.
const FRESH = 10_000;

// enter makes token the caller's: "" signs nobody in.
function enter(token: string) {
  signedIn = token !== "";
  authorize(token);
  caller++;
  // Drop what was loaded for the previous caller.
  queryClient.clear();
  for (const listener of listeners) listener();
}

// start reads the installation's settings and finds out who is signed in.
// The web UI renders after it, so that its first requests go to the
// installation's API with the caller's token.
export async function start(): Promise<void> {
  if (__FAKE_API__) return;
  const { api, oidc } = await readSettings();
  if (api) reach(api);
  if (!oidc) return;
  // Load the OpenID Connect client only if there is an issuer.
  const { openIssuer } = await import("./issuer.ts");
  await signInWith(openIssuer(oidc, location.origin + RETURN));
}

// signInWith makes door the issuer that signs callers in, or leaves none if
// door is undefined. A caller who signed in before is signed in again. If the issuer has just
// sent the browser back, signInWith finishes the sign-in and goes on to
// where the caller was going.
export async function signInWith(door: Issuer | undefined): Promise<void> {
  issuer = door;
  renewWith(door && renew);
  failure = "";
  entered = 0;
  if (!door) return;
  const query = new URLSearchParams(location.search);
  if (location.pathname !== RETURN || !query.has("state")) {
    enter(await door.caller());
    return;
  }
  try {
    const { token, back } = await door.finish();
    history.replaceState(null, "", back);
    entered = Date.now();
    enter(token);
  } catch (error) {
    history.replaceState(null, "", RETURN);
    failure = error instanceof Error ? error.message : String(error);
  }
}

// renew asks the issuer for a new token after the API rejected the caller's.
async function renew() {
  const next = await issuer?.renew();
  if (next) authorize(next);
}

// signsIn reports whether there is an issuer to sign callers in.
export function signsIn(): boolean {
  return !!issuer;
}

// begin sends the browser to the issuer to sign in, and then back to the
// path back.
export function begin(back: string): Promise<void> {
  failure = "";
  return issuer!.begin(back);
}

// signInFailure returns why the last sign-in failed, or "".
export function signInFailure(): string {
  return failure;
}

// signIn signs in a mock account by its token.
export function signIn(token: string) {
  prefs.set(KEY, token || null);
  enter(token);
}

export function signOut() {
  prefs.set(KEY, null);
  void issuer?.forget();
  enter("");
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

// useCaller returns a number that changes whenever the caller does.
export function useCaller(): number {
  return useSyncExternalStore(subscribe, () => caller);
}

if (__FAKE_API__) enter(prefs.get(KEY) ?? "");
// A token that the API rejects has expired and could not be renewed, or is
// not valid for this installation.
onUnauthenticated(() => {
  if (!signedIn) return;
  if (Date.now() - entered < FRESH) {
    failure = "Aviary did not accept the sign-in";
  }
  signOut();
});
