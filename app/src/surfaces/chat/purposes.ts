import { skipToken, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect } from "react";
import type { Item, Work } from "../../client/api.ts";
import { purposeOf } from "./turn/tool.ts";

const purposesKey = (session: string) => ["purposes", session];

// What commands are for, by their terminals.
type Purposes = Readonly<Record<string, string>>;

// What tells what a command of the session is for, as the agent said when it
// ran it, if the window has shown that call.
export function usePurposes(
  session: string,
): (work: Work) => string | undefined {
  const { data } = useQuery<Purposes>({
    queryKey: purposesKey(session),
    queryFn: skipToken,
  });
  return ({ terminal_id }) => data?.[terminal_id ?? ""];
}

// Keeps what the calls among the items say of the commands that they ran.
export function useKeptPurposes(session: string, items?: readonly Item[]) {
  const client = useQueryClient();
  useEffect(() => {
    const told = (items ?? []).flatMap((item) => {
      const purpose = item.type === "tool_call" && purposeOf(item.input);
      if (!purpose) return [];
      return (item.content ?? []).flatMap(({ terminal_id }) =>
        terminal_id ? [[terminal_id, purpose]] : [],
      );
    });
    if (told.length === 0) return;
    client.setQueryData<Purposes>(purposesKey(session), (was) => ({
      ...was,
      ...Object.fromEntries(told),
    }));
  }, [client, session, items]);
}
