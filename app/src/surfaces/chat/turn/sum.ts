import { queryOptions, useQueries, useQuery } from "@tanstack/react-query";
import type { Api, Turn } from "../../../client/api.ts";
import { ended } from "../../../client/turn.ts";
import { useApi } from "../../../shell/queries.ts";
import {
  type Changed,
  changedIn,
  changedTurns,
  needsReview,
  reviewChanges,
} from "./change.ts";

// How much a turn changed: its files, each with how many lines were put in
// it and taken out if that is known, and the sum of those of all.
export interface Sum {
  paths: string[];
  files: Pick<Changed, "path" | "added" | "removed" | "incomplete">[];
  lines?: { added: number; removed: number };
}

function sumOf(files: Changed[]): Sum {
  return {
    paths: files.map((file) => file.path),
    files: files.map(({ path, added, removed, incomplete }) => ({
      path,
      added,
      removed,
      incomplete,
    })),
    lines: files.some((file) => file.incomplete)
      ? undefined
      : {
          added: files.reduce((sum, file) => sum + file.added, 0),
          removed: files.reduce((sum, file) => sum + file.removed, 0),
        },
  };
}

// The server leaves a large change out of a turn. It is read once the turn
// has ended, and only what it comes to is kept.
const sumQuery = (api: Api, session: string, turn: Turn) =>
  queryOptions({
    queryKey: ["changed", session, turn.id, turn.revision],
    queryFn: async ({ signal }) =>
      sumOf(await reviewChanges(api, session, turn, signal)),
    staleTime: Infinity,
    retry: false,
  });

// How much the turn changed, once it is known. near tells that the person
// may want to know.
export function useSum(session: string, turn: Turn, near = true) {
  const partial = needsReview(turn);
  const read = useQuery({
    ...sumQuery(useApi(), session, turn),
    enabled: partial && near && ended(turn),
  });
  const sum = partial ? read.data : sumOf(changedIn(turn));
  return sum?.paths.length ? sum : undefined;
}

// How many files the last of the turns with edits changed, or 0 while that
// is not known. What the server left out of a turn is known once the turn
// told its sum, and is not read for this.
export function useLastChanged(session: string, turns: Turn[]): number {
  const api = useApi();
  const edits = changedTurns(turns);
  const told = edits.findIndex((turn) => !needsReview(turn));
  const partial = told < 0 ? edits : edits.slice(0, told);
  const sums = useQueries({
    queries: partial.map((turn) => ({
      ...sumQuery(api, session, turn),
      enabled: false,
    })),
  });
  // One that turned out to change nothing leaves it to the one before.
  const last = sums.find(({ data }) => !data || data.paths.length > 0);
  if (last) return last.data?.paths.length ?? 0;
  return told < 0 ? 0 : changedIn(edits[told]!).length;
}
