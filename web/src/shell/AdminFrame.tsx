import { Outlet } from "react-router";
import { useMe } from "../api/queries.ts";
import { NotFound } from "./Signed.tsx";

// AdminFrame shows the screens of the administration, which apply to the
// whole installation, to administrators only.
export function AdminFrame() {
  return useMe().data!.admin ? <Outlet /> : <NotFound />;
}
