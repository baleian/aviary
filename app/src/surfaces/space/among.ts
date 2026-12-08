// One page of the space's settings takes the place of another, so that
// the address before them stays the one that the person came from.
export const among = {
  replace: true,
  state: (state: { fromApp?: boolean }) => state,
};
