import { Tooltip } from "@base-ui/react/tooltip";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { type RouterHistory, RouterProvider } from "@tanstack/react-router";
import { useState } from "react";
import { A2A } from "./client/a2a.ts";
import { Api, titleOf } from "./client/api.ts";
import { execProtocol, shellAddress } from "./client/shell.ts";
import { SignIn } from "./client/signin.ts";
import { Talk } from "./client/talk.ts";
import type { Platform } from "./platform/platform.ts";
import { createAppRouter } from "./routes.tsx";
import { meQuery } from "./shell/queries.ts";
import { actsIn } from "./shell/roles.ts";
import { sessionQuery } from "./surfaces/chat/queries.ts";
import { SettingsProvider } from "./shell/SettingsProvider.tsx";
import { draftsFor } from "./surfaces/chat/drafts.ts";
import { Terminals } from "./surfaces/chat/panels/terminals.ts";

// The app, where platform runs it, on the server that platform reaches.
export function App({
  platform,
  history,
}: {
  platform: Platform;
  history?: RouterHistory;
}) {
  const [{ queryClient, router }] = useState(() => {
    // A person whose sign-in is lost signs in again where they are, and
    // the shells that they opened close.
    const signIn = new SignIn(platform, () => {
      terminals.closeAll();
      void router.invalidate();
    });
    // A request that fails shows at once, with a way to try again.
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    const api = new Api(platform.server, signIn.fetch);
    // What a turn changes of its session is read again: its turns, the
    // session, and where it is in the lists of sessions.
    const talk = new Talk(
      new A2A(platform.server, signIn.fetch),
      (session) =>
        Promise.all(
          [["turns", session], ["session", session], ["sessions"]].map(
            (queryKey) =>
              queryClient.invalidateQueries(
                { queryKey },
                { throwOnError: queryKey[0] === "turns" },
              ),
          ),
        ),
      (session, title) => {
        // A new conversation can receive a title before its first read.
        const known = queryClient.getQueryData(
          sessionQuery(api, session).queryKey,
        );
        const me = queryClient.getQueryData(meQuery(api).queryKey);
        if (known && me && !actsIn(me, known)) return;
        void api.retitle(session, titleOf(title)).catch(() => {});
      },
    );
    // A shell in a session's sandbox, as the person who signed in.
    const terminals = new Terminals((session) =>
      signIn.socket(shellAddress(platform.server, session), [execProtocol]),
    );
    const router = createAppRouter(
      {
        api,
        queryClient,
        signIn,
        talk,
        terminals,
        drafts: draftsFor(platform.drafts),
      },
      history,
    );
    return { queryClient, router };
  });
  return (
    <SettingsProvider platform={platform}>
      <QueryClientProvider client={queryClient}>
        <Tooltip.Provider>
          <RouterProvider router={router} />
        </Tooltip.Provider>
      </QueryClientProvider>
    </SettingsProvider>
  );
}
