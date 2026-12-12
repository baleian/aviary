// What the message of an error says.
export const said = (error: unknown) =>
  error instanceof Error ? error.message : String(error);
