import { Tooltip } from "@base-ui/react/tooltip";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { type RouterHistory, RouterProvider } from "@tanstack/react-router";
import { useState } from "react";
import type { Api } from "./client/api.ts";
import type { Platform } from "./platform/platform.ts";
import { createAppRouter } from "./routes.tsx";
import { SettingsProvider } from "./shell/SettingsProvider.tsx";

// The app on a server, which api reaches, where platform runs it.
export function App({
  api,
  platform,
  history,
}: {
  api: Api;
  platform: Platform;
  history?: RouterHistory;
}) {
  const [{ queryClient, router }] = useState(() => {
    // A request that fails shows at once, with a way to try again.
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    return {
      queryClient,
      router: createAppRouter({ api, queryClient }, history),
    };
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
