import type { QueryClient } from "@tanstack/react-query";
import {
  createRootRouteWithContext,
  createRoute,
  createRouter,
  notFound,
  redirect,
  type RouterHistory,
} from "@tanstack/react-router";
import type { Api } from "./client/api.ts";
import {
  NoSpaces,
  NoSuchPage,
  NoSuchSpace,
  Unreachable,
} from "./shell/notices.tsx";
import { meQuery, spacesQuery } from "./shell/queries.ts";
import { Window } from "./shell/Window.tsx";

// What every route has: the installation's API, and what was read of it.
export interface Context {
  api: Api;
  queryClient: QueryClient;
}

// The frame draws once it knows who the caller is and which spaces they see.
const root = createRootRouteWithContext<Context>()({
  loader: ({ context: { api, queryClient } }) =>
    Promise.all([
      queryClient.ensureQueryData(meQuery(api)),
      queryClient.ensureQueryData(spacesQuery(api)),
    ]),
  component: Window,
  errorComponent: Unreachable,
  notFoundComponent: NoSuchPage,
});

// The address of the app itself leads to the first space.
const index = createRoute({
  getParentRoute: () => root,
  path: "/",
  loader: async ({ context: { api, queryClient } }) => {
    const [first] = await queryClient.ensureQueryData(spacesQuery(api));
    if (first) {
      throw redirect({
        to: "/s/$space",
        params: { space: first.name },
        replace: true,
      });
    }
  },
  component: NoSpaces,
});

const space = createRoute({
  getParentRoute: () => root,
  path: "/s/$space",
  loader: async ({ context: { api, queryClient }, params }) => {
    const spaces = await queryClient.ensureQueryData(spacesQuery(api));
    if (!spaces.some((other) => other.name === params.space)) throw notFound();
  },
  notFoundComponent: NoSuchSpace,
});

const routeTree = root.addChildren([index, space]);

// history is where the router keeps the address: the browser's, unless a
// test gives one of its own.
export function createAppRouter(context: Context, history?: RouterHistory) {
  return createRouter({ routeTree, context, history });
}

declare module "@tanstack/react-router" {
  interface Register {
    router: ReturnType<typeof createAppRouter>;
  }
}
