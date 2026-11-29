// Which rows of a long list are worth drawing, and how much empty space stands in
// for the rest. A fan-out puts one row per node in the run detail's step list, and
// ten thousand of them cost 138,408 DOM elements and four fifths of the main
// thread.
//
// Rows are not one height, so a measured height wins wherever there is one and
// `estimate` stands in for rows nobody has drawn yet. A wrong estimate costs
// scroll fidelity and never costs a row: the spacers use the same arithmetic.

export type RowWindow = {
  // Half-open: rows [start, end) are the ones to draw.
  start: number;
  end: number;
  padTop: number;
  padBottom: number;
};

const height = (heights: number[], i: number, estimate: number) =>
  heights[i] > 0 ? heights[i] : estimate;

// `top` is where the viewport's top sits in the list's own coordinates, so it is
// negative until the list has scrolled up to meet it. `overscan` is drawn either
// side so a flick of the wheel lands on rows that are already there.
export function rowWindow(
  heights: number[],
  estimate: number,
  top: number,
  viewportHeight: number,
  overscan: number,
): RowWindow {
  const n = heights.length;
  const from = top - overscan;
  const to = top + viewportHeight + overscan;
  let y = 0;
  let start = -1;
  let end = n;
  let padTop = 0;
  for (let i = 0; i < n; i++) {
    const h = height(heights, i, estimate);
    if (start < 0 && y + h > from) {
      start = i;
      padTop = y;
    }
    if (start >= 0 && end === n && y >= to) end = i;
    y += h;
  }
  // Scrolled past the last row: nothing to draw, and the whole list is above.
  if (start < 0) {
    start = n;
    padTop = y;
  }
  if (end < start) end = start;
  let drawn = 0;
  for (let i = start; i < end; i++) drawn += height(heights, i, estimate);
  return { start, end, padTop, padBottom: Math.max(0, y - padTop - drawn) };
}

// Where row `index` starts, so a jump to a row nobody has drawn lands where the
// window is about to put it.
export function rowOffset(heights: number[], estimate: number, index: number): number {
  let y = 0;
  const stop = Math.min(index, heights.length);
  for (let i = 0; i < stop; i++) y += height(heights, i, estimate);
  return y;
}
