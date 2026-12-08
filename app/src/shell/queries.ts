import { queryOptions, useSuspenseQuery } from "@tanstack/react-query";
import { useParams, useRouteContext } from "@tanstack/react-router";
import type { Api } from "../client/api.ts";
import type { SignIn } from "../client/signin.ts";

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
