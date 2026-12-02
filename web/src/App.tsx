import { lazy, Suspense } from "react";
import { Navigate, Route, Routes } from "react-router";
import { useProjects } from "./api/queries.ts";
import { prefs } from "./lib/prefs.ts";
import { Account } from "./screens/Account.tsx";
import { Roles } from "./screens/admin/Roles.tsx";
import { Agents } from "./screens/agents/Agents.tsx";
import { McpServerPage } from "./screens/connections/McpServer.tsx";
import { McpServers } from "./screens/connections/McpServers.tsx";
import { Providers } from "./screens/connections/Providers.tsx";
import { Stores } from "./screens/connections/Stores.tsx";
import { Members } from "./screens/members/Members.tsx";
import { Overview } from "./screens/Overview.tsx";
import { Projects } from "./screens/Projects.tsx";
import { SignIn } from "./screens/SignIn.tsx";
import { AdminFrame } from "./shell/AdminFrame.tsx";
import { ProjectFrame } from "./shell/ProjectFrame.tsx";
import { NotFound, Signed, Wait } from "./shell/Signed.tsx";
import { Toasts } from "./ui/Toasts.tsx";

// The workspace is loaded on first use: it brings the Markdown renderer,
// which no other screen needs.
const Workspace = lazy(async () => {
  const module = await import("./screens/workspace/Workspace.tsx");
  return { default: module.Workspace };
});

// Home redirects to the last viewed project, the caller's only project, or
// else the project list.
function Home() {
  const projects = useProjects().data ?? [];
  const last = prefs.get("project");
  const known =
    projects.find((project) => project.slug === last) ??
    (projects.length === 1 ? projects[0] : undefined);
  return <Navigate to={known ? `/p/${known.slug}` : "/projects"} replace />;
}

export function App() {
  return (
    <>
      <Routes>
        <Route path="/signin" element={<SignIn />} />
        <Route element={<Signed />}>
          <Route index element={<Home />} />
          <Route path="/projects" element={<Projects />} />
          <Route path="/p/:project" element={<ProjectFrame />}>
            <Route index element={<Overview />} />
            <Route path="agents" element={<Agents />} />
            <Route
              path="agents/:agent/*"
              element={
                <Suspense fallback={<Wait />}>
                  <Workspace />
                </Suspense>
              }
            />
            <Route path="providers" element={<Providers />} />
            <Route path="mcp-servers" element={<McpServers />} />
            <Route path="mcp-servers/:server" element={<McpServerPage />} />
            <Route path="secret-stores" element={<Stores />} />
            <Route path="members" element={<Members />} />
            <Route path="*" element={<NotFound />} />
          </Route>
          <Route path="/admin" element={<AdminFrame />}>
            <Route index element={<Navigate to="roles" replace />} />
            <Route path="roles" element={<Roles />} />
          </Route>
          <Route path="/me" element={<Account />} />
          <Route path="*" element={<NotFound />} />
        </Route>
      </Routes>
      <Toasts />
    </>
  );
}
