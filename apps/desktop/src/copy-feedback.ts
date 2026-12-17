import { useCallback, useEffect, useMemo, useRef, useState } from "react";

import { i18n } from "./i18n";

export type CopyState = "idle" | "copied" | "failed";

export interface CopyFeedback {
  /** Key of the copy target currently showing feedback, or null. */
  activeKey: string | null;
  state: CopyState;
  /** `text` may still be loading, such as a body read on demand. */
  copy: (key: string, text: string | Promise<string>) => void;
}

const FEEDBACK_DURATION_MS = 1600;

async function writeClipboard(text: string | Promise<string>): Promise<void> {
  if (typeof text !== "string") {
    // The click that asked for the copy is over by the time the text loads,
    // and WebKit drops a write that comes after it. Handing the clipboard a
    // pending item keeps the write inside the click.
    if (
      typeof ClipboardItem !== "undefined" &&
      typeof navigator.clipboard?.write === "function"
    ) {
      const blob = text.then(
        (value) => new Blob([value], { type: "text/plain" }),
      );
      // A failed read is reported below; the clipboard may never look at
      // this promise, such as when building the item throws.
      blob.catch(() => {});
      try {
        await navigator.clipboard.write([
          new ClipboardItem({ "text/plain": blob }),
        ]);
        return;
      } catch {
        // Fall through to a plain write once the text is here.
      }
    }
    text = await text;
  }
  if (navigator.clipboard?.writeText) {
    await navigator.clipboard.writeText(text);
    return;
  }
  // WKWebView has shown silent no-op clipboard behavior; a visible
  // fallback beats a button that appears to do nothing.
  const area = document.createElement("textarea");
  area.value = text;
  area.setAttribute("readonly", "");
  area.style.position = "fixed";
  area.style.opacity = "0";
  document.body.appendChild(area);
  area.select();
  try {
    if (!document.execCommand("copy")) {
      throw new Error("execCommand copy failed");
    }
  } finally {
    area.remove();
  }
}

export function useCopyFeedback(): CopyFeedback {
  const [activeKey, setActiveKey] = useState<string | null>(null);
  const [state, setState] = useState<CopyState>("idle");
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(
    () => () => {
      if (timerRef.current !== null) clearTimeout(timerRef.current);
    },
    [],
  );

  const copy = useCallback((key: string, text: string | Promise<string>) => {
    void writeClipboard(text)
      .then(() => {
        setActiveKey(key);
        setState("copied");
      })
      .catch(() => {
        setActiveKey(key);
        setState("failed");
      })
      .finally(() => {
        if (timerRef.current !== null) clearTimeout(timerRef.current);
        timerRef.current = setTimeout(() => {
          setActiveKey(null);
          setState("idle");
        }, FEEDBACK_DURATION_MS);
      });
  }, []);

  // Stable between copies, so memoized rows that take it skip re-renders.
  return useMemo(() => ({ activeKey, state, copy }), [activeKey, state, copy]);
}

export function copyButtonLabel(
  feedback: CopyFeedback,
  key: string,
  idleLabel = i18n.t("common.copy"),
  copiedLabel = i18n.t("common.copied"),
): string {
  if (feedback.activeKey !== key) return idleLabel;
  return feedback.state === "failed"
    ? i18n.t("common.copyFailed")
    : copiedLabel;
}
