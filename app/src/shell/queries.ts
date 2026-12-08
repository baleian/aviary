import {
  queryOptions,
  useQueryClient,
  useSuspenseQuery,
} from "@tanstack/react-query";
import { useParams, useRouteContext, useRouter } from "@tanstack/react-router";
import { useMemo } from "react";
import type { Api } from "../client/api.ts";
import type { SignIn } from "../client/signin.ts";
import type { Talk } from "../client/talk.ts";
import type { Terminals } from "../surfaces/chat/terminals.ts";

// What the window's frame reads of the installation. The routes read it
// before they draw, so the hooks have it at once.
export const meQuery = (api: Api) =>
  queryOptions({
    queryKey: ["me"],
    queryFn: ({ signal }) => api.me(signal),
  });

export const spacesQuery = (api: Api) =>
  queryOptions({
    queryKey: ["spaces"],
    queryFn: ({ signal }) => api.spaces(signal),
  });

export function useApi(): Api {
  return useRouteContext({
    from: "__root__",
    select: (context) => context.api,
  });
}

export function useSignIn(): SignIn {
  return useRouteContext({
    from: "__root__",
    select: (context) => context.signIn,
  });
}

// What the person has written under the name and not sent, as the window
// keeps it: for a field to begin with, and to keep as it is written.
export function useDraft(name: string): Draft {
  const drafts = useRouteContext({
    from: "__root__",
    select: (context) => context.drafts,
  });
  return useMemo(
    () => ({
      read: () => drafts.read(`aviary.draft.${name}`) ?? "",
      write: (text) => drafts.write(`aviary.draft.${name}`, text || null),
    }),
    [drafts, name],
  );
}

export interface Draft {
  read: () => string;
  write: (text: string) => void;
}

export function useTalk(): Talk {
  return useRouteContext({
    from: "__root__",
    select: (context) => context.talk,
  });
}

// The terminals of the sessions' sandboxes that the window holds.
export function useTerminals(): Terminals {
  return useRouteContext({
    from: "__root__",
    select: (context) => context.terminals,
  });
}

// Signs the person out. Their shells close, and what was read as them goes
// once the window has closed on them.
export function useSignOut() {
  const signIn = useSignIn();
  const terminals = useTerminals();
  const router = useRouter();
  const queryClient = useQueryClient();
  return async () => {
    signIn.signOut();
    terminals.closeAll();
    await router.invalidate();
    queryClient.clear();
  };
}

export function useMe() {
  return useSuspenseQuery(meQuery(useApi())).data;
}

export function useSpaces() {
  return useSuspenseQuery(spacesQuery(useApi())).data;
}

// The space of the address, among those that the caller sees.
export function useSpace() {
  const { space } = useParams({ strict: false });
  return useSpaces().find((other) => other.name === space);
}
