import { createContext, useContext } from "react";

// What the components of a surface share: the component whose action is on
// its way, and whether the inputs only show what was given.
export interface Standing {
  busy?: string;
  locked: boolean;
}

export const StandingContext = createContext<Standing>({ locked: false });

export function useStanding(): Standing {
  return useContext(StandingContext);
}
