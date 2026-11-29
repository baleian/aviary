import { createContext, useContext } from "react";

// State that a surface's components share: busy is the component whose
// action is being sent, and locked makes the inputs read-only.
export interface Standing {
  busy?: string;
  locked: boolean;
}

export const StandingContext = createContext<Standing>({ locked: false });

export function useStanding(): Standing {
  return useContext(StandingContext);
}
