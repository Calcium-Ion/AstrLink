import { afterEach, describe, expect, it, vi } from "vitest";
import { Pen, type Box, type CrewPalette } from "./live-crew-draw";

/** Record which bitmaps get copied, including the offset of each crop. */
function drawing(stampBytes?: number, m = 1) {
  const copies = vi.fn();
  const clear = vi.fn();
  vi.stubGlobal("document", {
    createElement: () => ({
      getContext: () => ({ drawImage: copies, clearRect: clear }),
    }),
  });
  const blit = vi.fn();
  const pen = new Pen(
    { drawImage: blit } as unknown as CanvasRenderingContext2D,
    {
      W: 1006,
      H: 280,
      m,
      dpr: 2,
      font: "system-ui",
      palette: {} as CrewPalette,
      stampBytes,
    },
  );
  return { pen, copies, blit, clear };
}

describe("crew bitmap cache", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("evicts the least recently used bitmaps by bytes and skips oversized ones", () => {
    // A 7 by 7 stamp plus the pen's padding occupies 10 * 10 * 4 bytes.
    const { pen, blit } = drawing(800);
    const painted: string[] = [];
    const draw = (key: string, size = 7) =>
      pen.stamp(key, 0, 0, [0, 0, size, size], () => {
        painted.push(key);
      });
    draw("a");
    draw("b");
    draw("a");
    draw("large", 20);
    draw("large", 20);
    draw("c");
    draw("a");
    draw("b");
    expect(painted).toEqual(["a", "b", "large", "large", "c", "b"]);
    expect(blit).toHaveBeenCalledTimes(8);
  });

  it("preserves the pixel origin and budgets the reusable surface along with its crops", () => {
    // One 23 by 19 workspace and one 9 by 9 crop fit at a time.
    const { pen, copies, blit, clear } = drawing((23 * 19 + 9 * 9) * 4, 1.25);
    const draw = (key: string) =>
      pen.stamp(key, 11, 17, [-8, -6, 8, 6], () => [-2, -3, 2, 1]);
    draw("a");
    draw("a");
    const surface = copies.mock.calls[0][0];
    expect(copies.mock.calls[0]).toEqual([surface, 7, 4, 9, 9, 0, 0, 9, 9]);
    expect(blit.mock.calls[0]).toEqual([
      expect.objectContaining({ width: 9, height: 9 }),
      9,
      16,
    ]);
    expect(blit.mock.calls[1][0]).toBe(blit.mock.calls[0][0]);
    draw("b");
    draw("a");
    expect(copies).toHaveBeenCalledTimes(3);
    expect(copies.mock.calls[2][0]).toBe(surface);
    expect(clear).toHaveBeenCalledTimes(2);
    expect(clear).toHaveBeenCalledWith(0, 0, 23, 19);
  });

  it("leaves pens outside the overview at their original size", () => {
    const { pen, copies, blit } = drawing();
    const paint = (): Box => [-2, -3, 2, 1];
    pen.stamp("original", 11, 17, [-8, -6, 8, 6], paint);
    expect(copies).not.toHaveBeenCalled();
    expect(blit.mock.calls[0]).toEqual([
      expect.objectContaining({ width: 19, height: 15 }),
      2,
      10,
    ]);
  });
});
