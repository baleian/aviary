import { memo, useId } from "react";
import styles from "./Bird.module.css";
import { shown, type Species, usePlumage } from "./plumage.ts";
import { stirs } from "./stirs.ts";

// Every bird has the same body and wing, in a box of 100 by 91 at whose foot
// it stands: what tells one from another is what they wear.
const body =
  "M61 13C74 13 83 22 83 34C83 38 82.4 41 81.4 44.5C85 66 69 84 45 84C36 84 28 82 22 77.5L6.5 86.5C4.5 87.6 2.6 85.4 3.8 83.5L23 56C26.5 42 36 32 42.5 24.5C46.6 17.4 53 13 61 13Z";
const folded = "M50 43C62 55 55 74 17 77.5C21 60 32 45 50 43Z";

const beaks: Record<Species["beak"], string> = {
  cone: "M80 25C87 26 92.4 29.4 95.8 33.2C91 36 86.4 38 80.6 38.8Z",
  thin: "M80 28L94.6 33.4L81 37Z",
  long: "M79 25.8L105 34.2L81 38.6Z",
  curved: "M79 25.6C92 26 100.6 32 104.6 42.4C97.4 36.6 90 35.6 81 36.6Z",
  hook: "M77 21.6C90 20.6 95.4 30 90.2 43.4C87.2 38.6 84.6 38.4 80 40Z",
  puffin: "M77 19.8C89 19.8 97.4 27 99.4 37.2C93 41.4 87 43.4 79 44Z",
  toucan: "M77 17.6C96 14.6 110.4 23 113.4 40.4C102 36.4 91 38.4 80 42.4Z",
};

const crests = {
  tall: "M50 20C46 9 44 4 41 -2C52 1 63 7 69 15Z",
  swept: "M45 23C38 18 32 15 24 13.5C36 8 52 9 63 14Z",
};

const dots: [number, number][] = [
  [45, 50],
  [38, 55],
  [48, 57],
  [31, 62],
  [41, 63],
  [49, 65],
  [25, 69],
  [34, 70],
  [43, 71],
];
const scales: [number, number][] = [
  [48, 48],
  [41, 51],
  [51, 56],
  [44, 58],
  [35, 58],
  [51, 65],
  [44, 67],
  [36, 67],
  [28, 67],
];
const specks: [number, number][] = [
  [70, 52],
  [76, 60],
  [66, 62],
  [73, 70],
  [62, 73],
  [56, 38],
  [49, 32],
];

// An eye is the same in both themes.
const pupil = "#171b23";
const white = "#f7f6f2";

// What is drawn on the wing: lines of a width, or a shape.
function Pattern({ of, color }: { of: Species; color: string }) {
  const lines = (width: number, ...paths: string[]) => (
    <path
      d={paths.join("")}
      fill="none"
      stroke={color}
      strokeWidth={width}
      strokeLinecap="round"
    />
  );
  switch (of.pattern) {
    case "dots":
      return dots.map(([x, y]) => (
        <circle key={`${x} ${y}`} cx={x} cy={y} r="1.9" fill={color} />
      ));
    case "scales":
      return lines(
        2,
        ...scales.map(([x, y]) => `M${x - 4} ${y}A4 4 0 0 0 ${x + 4} ${y}`),
      );
    case "lines":
      return lines(2.4, "M47 51C48 60 40 68 25 72", "M41 52C41 59 35 64 25 67");
    case "bars":
      return lines(4, "M28 50C38 54 48 56 60 55", "M22 58C34 63 46 66 58 65");
    case "bar":
      return lines(5, "M25 55C36 60 47 62 60 60");
    case "stripes":
      return lines(
        4,
        "M34 46C44 49 52 51 62 50",
        "M26 53C37 58 48 60 61 58",
        "M21 61C33 67 45 69 58 67",
        "M18 69C28 74 38 76 48 74.5",
      );
    case "tip":
      return (
        <path
          d="M14 79C18 68.6 23 60.4 28.6 54.6C34 62 42 66 54 65C46.6 73 36 77.8 14 79Z"
          fill={color}
        />
      );
    case "shoulder":
      return (
        <path
          d="M50 42C59 50 59 58 51 65C44 62 38 56 35 48C40 44 45 42.6 50 42Z"
          fill={color}
        />
      );
  }
}

// An agent as a bird, which stands on what is under it. It sleeps while the
// sandboxes of its sessions do, and beats its wing while it works. Without a
// name it is the canary of the house. It says nothing that the words beside
// it do not.
export const Bird = memo(function Bird({
  name,
  look,
  size,
  state = "awake",
  className = "",
}: {
  name?: string;
  // What to draw in place of what the agent of the name is.
  look?: string;
  size: number;
  state?: "awake" | "asleep" | "busy";
  className?: string;
}) {
  const { species: of, turned } = usePlumage(name, look);
  const id = useId().replaceAll(":", "");
  const ringed = of.ring || of.mask || (of.cap && !of.cheek && !of.face);
  const patch = (d: string, color?: string, by = turned) =>
    color && <path d={d} fill={shown(color, by)} />;
  // A beak is as it is on any, unless the bird is known by its color.
  const beak = of.tones.includes(of.beakOf) ? turned : 0;
  return (
    <svg
      ref={stirs}
      className={`${styles.bird} ${className}`}
      data-state={state}
      width={size}
      height={size * 0.95}
      viewBox="0 -4 100 95"
      aria-hidden
    >
      <defs>
        <clipPath id={`${id}b`}>
          <path d={body} />
        </clipPath>
        <clipPath id={`${id}w`}>
          <path d={folded} />
        </clipPath>
      </defs>
      <path className={styles.legs} d="M46 82L47.4 92M54.4 81L56.6 92" />
      <g className={styles.whole}>
        {of.crest === "fan" ? (
          [-62, -40, -18, 4].map((turn) => (
            <g key={turn} transform={`rotate(${turn} 59 26)`}>
              {patch(
                "M59 26C54.6 14 54.4 5 59 -3C63.6 5 63.4 14 59 26Z",
                of.body,
              )}
              {patch(
                "M59 -3C61.8 1.6 62.6 4.4 62.4 7.4H55.6C55.4 4.4 56.2 1.6 59 -3Z",
                of.wing,
              )}
            </g>
          ))
        ) : (
          <>{of.crest && patch(crests[of.crest], of.cap ?? of.body)}</>
        )}
        {of.tail === "long" &&
          patch("M24 56L-8 88C-10 91 -7 94 -4 92L30 78Z", of.body)}
        {patch(beaks[of.beak], of.beakOf, beak)}
        {of.beak === "puffin" && (
          <>
            {patch(
              "M77 19.8C81.4 27 82 36 79 44C82 43.8 83.6 43.5 85.4 43.1C87 35 86 27 83.4 20.5C81.8 20 80 19.8 77 19.8Z",
              "#52637a",
              0,
            )}
            {patch(
              "M83.4 20.5C86 27 87 35 85.4 43.1L88.2 42.3C89.8 35 88.8 27.6 86.3 21.6Z",
              "#f4cf74",
              0,
            )}
          </>
        )}
        {of.beak === "toucan" &&
          patch(
            "M108 28.2C111 32 112.8 36 113.4 40.4C109.6 39 106.4 38.2 103.2 38.2C106 35 107.6 32 108 28.2Z",
            of.body,
          )}
        {/* All that is in the body is cut to it at once, for no color to
            bleed at its edge. */}
        <g clipPath={`url(#${id}b)`}>
          {patch("M-10 0H110V100H-10Z", of.body)}
          {patch(
            "M88 40C72 40 60 48 57 60C54 73 44 80 20 82L30 96H96V40Z",
            of.breast,
          )}
          {patch("M80 62C70 70 56 76 28 80L30 96H92Z", of.belly)}
          {patch(
            "M62 27C66 20 76 18 86 22L86 50C76 52 64 46 61 38C59.6 34 60 30 62 27Z",
            of.face,
          )}
          {patch("M90 37C80 37 72 39 68 43C70 51 78 55 90 54Z", of.throat)}
          {of.collar && (
            <path
              d="M88 47C76 52 62 49 50 38"
              fill="none"
              stroke={shown(of.collar, turned)}
              strokeWidth="4.5"
            />
          )}
          {patch("M36 34C46 27 62 24.5 88 26V6H36Z", of.cap)}
          {patch(
            "M58 35C60 30 70 29.6 77 33.4C76 41 70 45 64 43.6C60 42.6 57 39 58 35Z",
            of.cheek,
          )}
          {patch(
            "M90 26.6C80 24.6 70 25 58 29.4C60 33.6 66 35.6 73 35.6C79 35.6 84 36 90 38Z",
            of.mask,
          )}
          {of.specks &&
            specks.map(([x, y]) => (
              <circle
                key={`${x} ${y}`}
                cx={x}
                cy={y}
                r="1.5"
                fill={shown(of.specks!, turned)}
              />
            ))}
        </g>
        <g className={styles.wing}>
          <g clipPath={`url(#${id}w)`}>
            {patch("M0 30H70V90H0Z", of.wing)}
            <Pattern of={of} color={shown(of.mark, turned)} />
          </g>
        </g>
        {state === "asleep" ? (
          <path
            d="M65.4 29.2A4.4 4.4 0 0 0 73.6 30"
            fill="none"
            stroke={ringed ? white : pupil}
            strokeWidth="2.1"
            strokeLinecap="round"
          />
        ) : (
          <g className={styles.eye} data-eye>
            {ringed && <circle cx="69.4" cy="30" r="4.7" fill={white} />}
            <circle cx="69.8" cy="30" r="3.2" fill={pupil} />
            <circle cx="71" cy="28.8" r="1.05" fill="#fff" />
          </g>
        )}
      </g>
    </svg>
  );
});
