// How long passes at least between two times that a window takes what its
// streams told, in milliseconds, and how long a window that draws no
// frames, as one that is not shown, waits before it takes it.
export const pace = { ms: 32, unseen: 250 };

// What tells that something changed, hundreds of times a second if it
// must, and what stops it. changed is called for all that was told until
// then, with a frame of the screen, and not again for a while.
export function paced(changed: () => void): {
  told: () => void;
  stop: () => void;
} {
  let waits = false;
  let frame = 0;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let taken = -Infinity;
  const take = () => {
    cancelAnimationFrame(frame);
    clearTimeout(timer);
    waits = false;
    taken = performance.now();
    changed();
  };
  const withFrame = () => {
    frame = requestAnimationFrame(take);
    timer = setTimeout(take, pace.unseen);
  };
  return {
    told() {
      if (waits) return;
      waits = true;
      const rest = pace.ms - (performance.now() - taken);
      if (rest > 0) timer = setTimeout(withFrame, rest);
      else withFrame();
    },
    stop() {
      cancelAnimationFrame(frame);
      clearTimeout(timer);
    },
  };
}
