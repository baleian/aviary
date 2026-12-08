import { type ErrorComponentProps, useRouter } from "@tanstack/react-router";
import { Button } from "../ui/Button.tsx";
import { Notice } from "./Notice.tsx";
import frame from "./Window.module.css";

// What the window says where an address has nothing to show.

export function Unreachable({ error }: ErrorComponentProps) {
  const router = useRouter();
  return (
    <div className={frame.window}>
      <Notice title="Could not reach the installation">
        <p>{error instanceof Error ? error.message : String(error)}</p>
        <Button onClick={() => router.invalidate()}>Try again</Button>
      </Notice>
    </div>
  );
}

export function NoSpaces() {
  return (
    <Notice title="No spaces">
      <p>You have no role in a space of this installation.</p>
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
