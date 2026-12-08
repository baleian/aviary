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
import type { SignIn } from "./client/signin.ts";
import {
  NoSpaces,
  NoSuchPage,
  NoSuchSpace,
  NotOpened,
  NotSignedIn,
} from "./shell/notices.tsx";
import { meQuery, spacesQuery } from "./shell/queries.ts";
import { Window } from "./shell/Window.tsx";
import { Agents, AgentsFailed } from "./surfaces/agents/Agents.tsx";
import { agentsQuery } from "./surfaces/agents/queries.ts";

// What every route has: the server's API, what was read of it, and the
// sign-in of the person who reads it.
export interface Context {
  api: Api;
  queryClient: QueryClient;
  signIn: SignIn;
}

const root = createRootRouteWithContext<Context>()();

// Where an identity provider sends a person back to. It completes their
// sign-in, and goes on to where they were going.
const callback = createRoute({
  getParentRoute: () => root,
  path: "/callback",
  loader: async ({ context: { signIn }, location }) => {
    const back = await signIn.finish(new URLSearchParams(location.searchStr));
    throw redirect({ href: back, replace: true });
  },
  errorComponent: NotSignedIn,
});

// The window, which opens for whoever may call the server: where callers
// sign in, the person signs in first. Its frame draws once it knows who the
// caller is and which spaces they see.
const frame = createRoute({
  getParentRoute: () => root,
  id: "window",
  beforeLoad: ({ context: { signIn }, location }) =>
    signIn.ready(location.href),
  loader: ({ context: { api, queryClient } }) =>
    Promise.all([
      queryClient.ensureQueryData(meQuery(api)),
      queryClient.ensureQueryData(spacesQuery(api)),
    ]),
  component: Window,
  errorComponent: NotOpened,
});

// The address of the app itself leads to the first space.
const index = createRoute({
  getParentRoute: () => frame,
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
  getParentRoute: () => frame,
  path: "/s/$space",
  loader: async ({ context: { api, queryClient }, params }) => {
    const spaces = await queryClient.ensureQueryData(spacesQuery(api));
    if (!spaces.some((other) => other.name === params.space)) throw notFound();
  },
  notFoundComponent: NoSuchSpace,
});

// The address of a space leads to its agents.
const spaceIndex = createRoute({
  getParentRoute: () => space,
  path: "/",
  beforeLoad: ({ params }) => {
    throw redirect({ to: "/s/$space/agents", params, replace: true });
  },
});

const agents = createRoute({
  getParentRoute: () => space,
  path: "agents",
  loader: ({ context: { api, queryClient }, params }) =>
    queryClient.ensureQueryData(agentsQuery(api, params.space)),
  component: Agents,
  errorComponent: AgentsFailed,
});

// Any other address, in the window.
const elsewhere = createRoute({
  getParentRoute: () => frame,
  path: "$",
  component: NoSuchPage,
});

const routeTree = root.addChildren([
  callback,
  frame.addChildren([
    index,
    space.addChildren([spaceIndex, agents]),
    elsewhere,
  ]),
]);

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
