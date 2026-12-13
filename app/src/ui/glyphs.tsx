import { createLucideIcon } from "lucide-react";

// A path that splits in two from left to right, for forking a session: the
// set's split, turned on its side.
export const Fork = createLucideIcon("fork", [
  ["path", { d: "M2 12h8.3a4 4 0 0 0 2.872-1.172L21 3", key: "stem" }],
  ["path", { d: "m15 15 6 6", key: "branch" }],
  ["path", { d: "M21 8V3h-5", key: "upper" }],
  ["path", { d: "M21 16v5h-5", key: "lower" }],
]);
