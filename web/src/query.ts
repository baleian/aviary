import { QueryClient } from "@tanstack/react-query";
import { ApiError } from "./api/client.ts";

// A query that the API rejects is not retried. Any other failure, such as no
// response, is retried twice.
export const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      retry: (failures, error) => !(error instanceof ApiError) && failures < 2,
    },
  },
});
