import { Tooltip } from "@base-ui/react/tooltip";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { type RouterHistory, RouterProvider } from "@tanstack/react-router";
import { useState } from "react";
import { Api } from "./client/api.ts";
import { SignIn } from "./client/signin.ts";
import type { Platform } from "./platform/platform.ts";
import { createAppRouter } from "./routes.tsx";
import { SettingsProvider } from "./shell/SettingsProvider.tsx";

// The app, where platform runs it, on the server that platform reaches.
export function App({
  platform,
  history,
}: {
  platform: Platform;
  history?: RouterHistory;
}) {
  const [{ queryClient, router }] = useState(() => {
    // A person whose sign-in is lost signs in again where they are.
    const signIn = new SignIn(platform, () => void router.invalidate());
    // A request that fails shows at once, with a way to try again.
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    const api = new Api(platform.server, signIn.fetch);
    const router = createAppRouter({ api, queryClient, signIn }, history);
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
