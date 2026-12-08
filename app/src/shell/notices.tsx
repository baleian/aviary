import { type ErrorComponentProps, useRouter } from "@tanstack/react-router";
import { Button } from "../ui/Button.tsx";
import { Notice } from "./Notice.tsx";
import frame from "./Window.module.css";

// What the window says where an address has nothing to show.

// What could not be read, why, and a way to read it again.
export function Failure({ title, error }: { title: string; error: unknown }) {
  const router = useRouter();
  return (
    <Notice title={title}>
      <p>{error instanceof Error ? error.message : String(error)}</p>
      <Button onClick={() => router.invalidate()}>Try again</Button>
    </Notice>
  );
}

export function Unreachable({ error }: ErrorComponentProps) {
  return (
    <div className={frame.window}>
      <Failure title="Could not reach the server" error={error} />
    </div>
  );
}

export function NoSpaces() {
  return (
    <Notice title="No spaces">
      <p>You have no role in a space on this server.</p>
    </Notice>
  );
}

export function NoSuchSpace() {
  return (
    <Notice title="No such space">
      <p>It does not exist, or you have no role in it.</p>
    </Notice>
  );
}

export function NoSuchPage() {
  return <Notice title="Page not found" />;
}
