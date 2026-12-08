import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { type RouterHistory, RouterProvider } from "@tanstack/react-router";
import { useState } from "react";
import type { Api } from "./client/api.ts";
import { createAppRouter } from "./routes.tsx";

// The app on an installation, which api reaches.
export function App({ api, history }: { api: Api; history?: RouterHistory }) {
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
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  );
}
