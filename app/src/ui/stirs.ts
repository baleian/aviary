// What birds do by themselves: one that is awake blinks, and one that
// sleeps draws a breath. Out of all on the page one does at a time, and
// nothing moves in between, so that a page full of birds is as little work
// for the browser as one without any.

const birds = new Set<SVGSVGElement>();
let timer: ReturnType<typeof setInterval> | undefined;

function stir() {
  const still = matchMedia("(prefers-reduced-motion: reduce)").matches;
  const bird = [...birds][Math.floor(Math.random() * birds.size)];
  if (!bird || still || document.hidden) return;
  if (bird.dataset.state === "asleep")
    bird.animate({ scale: ["1", "1.014 0.966", "1"] }, breath);
  else
    bird
      .querySelector("[data-eye]")
      ?.animate({ scale: ["1", "1 0.08", "1"] }, blink);
}

const breath = { duration: 2600, easing: "ease-in-out" };
const blink = { duration: 190, easing: "ease-in-out" };

// A ref for a bird, which stirs now and then while it is on the page.
export function stirs(bird: SVGSVGElement) {
  birds.add(bird);
  timer ??= setInterval(stir, 1200);
  return () => {
    birds.delete(bird);
    if (birds.size > 0) return;
    clearInterval(timer);
    timer = undefined;
  };
}
