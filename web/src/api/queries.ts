import { queryOptions, useQuery } from "@tanstack/react-query";
import { useCaller } from "../session/auth.ts";
import { api } from "./client.ts";
import type { Me, Project, Role } from "./types.ts";

// A record with tint, which picks its color: its index in the list that it
// came in, so that neighbors differ.
export type Tinted<T> = T & { tint: number };

// useMe reads the caller. The request fails with status 401 if nobody is
// signed in and the installation has an identity provider.
export function useMe() {
  const caller = useCaller();
  return useQuery({
    queryKey: ["me", caller],
    queryFn: () => api.get<Me>("/v1/me"),
  });
}

// useProjects reads the caller's projects, oldest first.
export function useProjects() {
  return useQuery({
    queryKey: ["projects"],
    queryFn: async () => {
      const { projects } = await api.get<{ projects: Project[] }>(
        "/v1/projects",
      );
      return projects.map((project, tint) => ({ ...project, tint }));
    },
  });
}

// rolesQuery reads what each role allows, which is the same in every
// project.
export const rolesQuery = queryOptions({
  queryKey: ["roles"],
  queryFn: async () => (await api.get<{ roles: Role[] }>("/v1/roles")).roles,
});

export function useRoles() {
  return useQuery(rolesQuery);
}
