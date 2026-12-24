import { render } from "@testing-library/react";
import { expect, test } from "vitest";
import { Prose } from "./Prose.tsx";

function drawn(text: string): string {
  const { container, unmount } = render(<Prose text={text} />);
  const { innerHTML } = container.firstElementChild!;
  unmount();
  return innerHTML;
}

// What follows a word of Korean is written right after it, also after what
// is in bold and ends with a bracket, a quote or a stop.
test.each([
  ["**강조**은", "<strong>강조</strong>은"],
  ["**강조(설명)**은 이렇다", "<strong>강조(설명)</strong>은 이렇다"],
  ['**"인용"**이라고', '<strong>"인용"</strong>이라고'],
  ["**값:**입니다", "<strong>값:</strong>입니다"],
  ["*기울임(설명)*은", "<em>기울임(설명)</em>은"],
  ["**`코드`**를", "<strong><code>코드</code></strong>를"],
  [
    "**강조(설명)**와 `**a(b)**와`",
    "<strong>강조(설명)</strong>와 <code>**a(b)**와</code>",
  ],
])("draws %s as it is meant", (text, html) => {
  expect(drawn(text)).toBe(`<p>${html}</p>`);
});

test.each([
  ["1차(01~04)와 이번(05~08)", "1차(01~04)와 이번(05~08)"],
  ["9~10시, 2~3명", "9~10시, 2~3명"],
  ["~~취소~~한 01~04, 05~08", "<del>취소</del>한 01~04, 05~08"],
])(
  "strikes out only what is between two tildes on each side: %s",
  (text, html) => {
    expect(drawn(text)).toBe(`<p>${html}</p>`);
  },
);

test.each([
  [
    "**bold**, *it*, ~~gone~~ and **bold (x)** then",
    "<strong>bold</strong>, <em>it</em>, <del>gone</del> and <strong>bold (x)</strong> then",
  ],
  ["**bold(x)**then", "**bold(x)**then"],
  ["snake_case and 2 * 3 * 4", "snake_case and 2 * 3 * 4"],
])("draws what is not Korean as others do: %s", (text, html) => {
  expect(drawn(text)).toBe(`<p>${html}</p>`);
});

// The styles break no word of a cell that is told to be Korean.
test("tells which cells of a table are in Korean", () => {
  const { container } = render(
    <Prose
      text={`| Name | 설명 | 状態 | ${"`file`"} |
|---|--:|---|---|
| Cache | **30초** 동안 | 完了 | **\`설정.json\`** |`}
    />,
  );
  const cells = [...container.querySelectorAll("th, td")];
  expect(cells.map((cell) => cell.getAttribute("lang"))).toEqual([
    null,
    "ko",
    null,
    null,
    null,
    "ko",
    null,
    "ko",
  ]);
  expect((cells[5] as HTMLElement).style.textAlign).toBe("right");
  expect(container.querySelector("[node]")).toBeNull();
});
