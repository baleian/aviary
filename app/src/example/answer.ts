// What the example installation's areas of the API have in common.

// What answers the requests of an area: with what the API would answer, or
// with null if the request is not one of the area's.
export type Handler = (
  url: URL,
  init?: RequestInit,
) => Response | null | Promise<Response | null>;

// An answer of the API that refuses the request, with its code and why.
export function refused(
  status: number,
  code: string,
  message: string,
): Response {
  return Response.json({ code, message }, { status });
}

export function notFound(message: string): Response {
  return refused(404, "not_found", message);
}

export function forbidden(): Response {
  return refused(
    403,
    "forbidden",
    "your role in the space does not allow this",
  );
}
