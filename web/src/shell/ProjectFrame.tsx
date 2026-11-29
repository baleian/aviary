import { useEffect } from "react";
import { Link, Outlet, useParams } from "react-router";
import { ApiError } from "../api/client.ts";
import { useFeed } from "../api/feed.ts";
import { useProjectContext } from "../api/project.ts";
import { sentence } from "../lib/format.ts";
import { prefs } from "../lib/prefs.ts";
import { Blank } from "../ui/Blank.tsx";
import { useAnnounce } from "./announce.tsx";
import { Wait } from "./Signed.tsx";

// Missing is shown for something that does not exist or that the caller
// cannot access.
export function Missing() {
  return (
    <Blank
      glyph="search"
      title="Not found"
      text="It does not exist, or you do not have access to it."
      actions={
        <Link className="btn pri" to="/projects">
          Go to your projects
        </Link>
      }
    />
  );
}

// Failed is shown for a failed request.
export function Failed({ error }: { error: Error }) {
  const refused = error instanceof ApiError && error.status === 403;
  return (
    <Blank
      glyph="warn"
      title={refused ? "You may not do this" : "Something went wrong"}
      text={sentence(error.message)}
      actions={
        <Link className="btn sec" to="/projects">
          Go to your projects
        </Link>
      }
    />
  );
}

// ProjectFrame loads the project in the path and passes it to the project's
// screens.
export function ProjectFrame() {
  const { project: slug = "" } = useParams();
  const found = useProjectContext(slug);
  const ready = found.state === "ready";
  const announce = useAnnounce(ready ? found.context : undefined);
  useFeed(ready ? found.context.project.id : undefined, announce);
  // Home opens the last viewed project.
  useEffect(() => {
    if (ready) prefs.set("project", slug);
  }, [ready, slug]);
  if (found.state === "pending") return <Wait />;
  if (found.state === "missing") return <Missing />;
  if (found.state === "failed") return <Failed error={found.error} />;
  return <Outlet context={found.context} />;
}
