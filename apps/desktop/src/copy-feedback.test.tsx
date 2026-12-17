// @vitest-environment happy-dom

import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { useCopyFeedback, type CopyFeedback } from "./copy-feedback";

let container: HTMLDivElement;
let root: Root;
let feedback: CopyFeedback;
const write = vi.fn<(items: ClipboardItem[]) => Promise<void>>();
const writeText = vi.fn<(text: string) => Promise<void>>();

function Harness() {
  feedback = useCopyFeedback();
  return null;
}

class FakeClipboardItem {
  constructor(readonly items: Record<string, Promise<Blob>>) {}
}

class ThrowingClipboardItem {
  constructor() {
    throw new TypeError("unsupported item");
  }
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

// Unhandled rejections surface after the microtasks run out.
const settle = () => new Promise((resolve) => setTimeout(resolve, 0));

beforeEach(async () => {
  (
    globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }
  ).IS_REACT_ACT_ENVIRONMENT = true;
  write.mockReset().mockResolvedValue(undefined);
  writeText.mockReset().mockResolvedValue(undefined);
  Object.defineProperty(navigator, "clipboard", {
    configurable: true,
    value: { write, writeText },
  });
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  await act(async () => root.render(<Harness />));
});

afterEach(async () => {
  await act(async () => root.unmount());
  container.remove();
  delete (navigator as { clipboard?: unknown }).clipboard;
  vi.unstubAllGlobals();
});

describe("useCopyFeedback with text still loading", () => {
  it("hands the clipboard a pending item inside the click", async () => {
    vi.stubGlobal("ClipboardItem", FakeClipboardItem);
    const text = deferred<string>();

    act(() => feedback.copy("bundle", text.promise));
    // Written before the text arrives, while the click still counts.
    expect(write).toHaveBeenCalledTimes(1);
    expect(writeText).not.toHaveBeenCalled();
    const [item] = write.mock.calls[0]![0] as unknown as FakeClipboardItem[];

    await act(async () => {
      text.resolve("copied text");
      await settle();
    });
    await expect(
      item!.items["text/plain"]!.then((blob) => blob.text()),
    ).resolves.toBe("copied text");
    expect(feedback.activeKey).toBe("bundle");
    expect(feedback.state).toBe("copied");
  });

  it("writes plain text once it loads when the item cannot be built", async () => {
    vi.stubGlobal("ClipboardItem", ThrowingClipboardItem);
    const text = deferred<string>();

    act(() => feedback.copy("bundle", text.promise));
    expect(writeText).not.toHaveBeenCalled();
    await act(async () => {
      text.resolve("copied text");
      await settle();
    });
    expect(write).not.toHaveBeenCalled();
    expect(writeText).toHaveBeenCalledWith("copied text");
    expect(feedback.state).toBe("copied");
  });

  it("reports a failed read without leaving a rejection unhandled", async () => {
    vi.stubGlobal("ClipboardItem", ThrowingClipboardItem);
    const unhandled = vi.fn();
    process.on("unhandledRejection", unhandled);
    try {
      const text = deferred<string>();
      act(() => feedback.copy("bundle", text.promise));
      await act(async () => {
        text.reject(new Error("read failed"));
        await settle();
      });
      await settle();
      expect(writeText).not.toHaveBeenCalled();
      expect(feedback.activeKey).toBe("bundle");
      expect(feedback.state).toBe("failed");
      expect(unhandled).not.toHaveBeenCalled();
    } finally {
      process.off("unhandledRejection", unhandled);
    }
  });
});
