// @vitest-environment happy-dom

import { act, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const notifyMocks = vi.hoisted(() => ({
  success: vi.fn(),
  warning: vi.fn(),
  error: vi.fn(),
}));

vi.mock("./notify", () => ({ notify: notifyMocks }));

import { settleClosedLayer } from "./lib/test-layer-settle";
import {
  ServiceKeysEditor,
  type ServiceKeysEditorProps,
} from "./ServiceKeysEditor";
import type { DraftServiceKey } from "./service-key-pool-model";
import type { KeyRotationStrategy } from "./service-model";

function setInputValue(
  input: HTMLInputElement | HTMLTextAreaElement,
  value: string,
): void {
  const proto =
    input instanceof HTMLTextAreaElement
      ? HTMLTextAreaElement.prototype
      : HTMLInputElement.prototype;
  Object.getOwnPropertyDescriptor(proto, "value")!.set!.call(input, value);
  input.dispatchEvent(new Event("input", { bubbles: true }));
}

function pasteEvent(text: string): Event {
  const event = new Event("paste", { bubbles: true, cancelable: true });
  Object.defineProperty(event, "clipboardData", {
    configurable: true,
    value: {
      getData: (type: string) =>
        type === "text" || type === "text/plain" ? text : "",
    },
  });
  return event;
}

function Harness({
  initialKeys,
  initialStrategy = "priority",
  onSnapshot,
  ...rest
}: {
  initialKeys: DraftServiceKey[];
  initialStrategy?: KeyRotationStrategy;
  onSnapshot?: (state: {
    keys: DraftServiceKey[];
    strategy: KeyRotationStrategy;
  }) => void;
} & Omit<
  ServiceKeysEditorProps,
  "keys" | "strategy" | "onChange" | "onStrategyChange"
>) {
  const [keys, setKeys] = useState<DraftServiceKey[]>(initialKeys);
  const [strategy, setStrategy] =
    useState<KeyRotationStrategy>(initialStrategy);
  return (
    <ServiceKeysEditor
      {...rest}
      keys={keys}
      onChange={(next) => {
        setKeys(next);
        onSnapshot?.({ keys: next, strategy });
      }}
      onStrategyChange={(next) => {
        setStrategy(next);
        onSnapshot?.({ keys, strategy: next });
      }}
      strategy={strategy}
    />
  );
}

describe("ServiceKeysEditor", () => {
  let container: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
    (
      globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }
    ).IS_REACT_ACT_ENVIRONMENT = true;
    notifyMocks.success.mockReset();
    notifyMocks.warning.mockReset();
    notifyMocks.error.mockReset();
    container = document.createElement("div");
    document.body.append(container);
    root = createRoot(container);
  });

  afterEach(async () => {
    await act(async () => root.unmount());
    container.remove();
    vi.restoreAllMocks();
  });

  it("changes strategy, adds, reorders, toggles, rotates, and removes keys", async () => {
    const now = new Date("2026-12-18T08:00:00Z");
    const onTestKey = vi.fn();
    const onClearKeyRisk = vi.fn();
    let latest: { keys: DraftServiceKey[]; strategy: KeyRotationStrategy } = {
      keys: [],
      strategy: "priority",
    };

    const initialKeys: DraftServiceKey[] = [
      {
        clientKey: "key_01",
        id: "key_01",
        label: "Primary",
        enabled: true,
        secret: "",
        credentialHint: "…8f2a",
      },
      {
        clientKey: "key_02",
        id: "key_02",
        label: "Cooling",
        enabled: true,
        secret: "",
        credentialHint: "…3b1c",
        cooldownUntil: "2026-12-18T08:00:42Z",
      },
      {
        clientKey: "key_03",
        id: "key_03",
        label: "Suspended",
        enabled: true,
        secret: "",
        credentialHint: "…9c0d",
        risk: {
          state: "suspended",
          code: "invalid_api_key",
          message: "API key revoked",
          observed_at: "2026-12-18T07:55:00Z",
        },
      },
    ];

    await act(async () =>
      root.render(
        <Harness
          initialKeys={initialKeys}
          now={now}
          onClearKeyRisk={onClearKeyRisk}
          onSnapshot={(snapshot) => {
            latest = snapshot;
          }}
          onTestKey={onTestKey}
        />,
      ),
    );

    expect(
      container.querySelector('[data-testid="service-keys-summary-badge"]')
        ?.textContent,
    ).toBe("1 / 3 把 Key 可用");
    expect(container.textContent).toContain("429 · 42s");
    expect(container.textContent).toContain("密钥无效");

    // Switch strategy to round_robin
    const roundRobinBtn = [
      ...container.querySelectorAll<HTMLButtonElement>("button"),
    ].find((btn) => btn.textContent === "轮询均摊")!;
    await act(async () => roundRobinBtn.click());
    expect(latest.strategy).toBe("round_robin");

    // Test & clear risk actions on saved keys
    const testButtons = container.querySelectorAll<HTMLButtonElement>(
      '[data-testid="editor-key-test"]',
    );
    await act(async () => testButtons[0].click());
    expect(onTestKey).toHaveBeenCalledWith("key_01");

    const clearButtons = container.querySelectorAll<HTMLButtonElement>(
      '[data-testid="editor-key-clear-risk"]',
    );
    expect(clearButtons).toHaveLength(2);
    await act(async () => clearButtons[1].click());
    expect(onClearKeyRisk).toHaveBeenCalledWith("key_03");

    // Move first key down
    const moveDownButtons = container.querySelectorAll<HTMLButtonElement>(
      '[data-testid="editor-key-move-down"]',
    );
    await act(async () => moveDownButtons[0].click());
    expect(latest.keys.map((k) => k.id)).toEqual([
      "key_02",
      "key_01",
      "key_03",
    ]);

    // Rotate key_02 then cancel, verify hint returns
    const rotateButtons = container.querySelectorAll<HTMLButtonElement>(
      '[data-testid="editor-key-rotate"]',
    );
    await act(async () => rotateButtons[0].click());
    const secretInput = container.querySelector<HTMLInputElement>(
      '[data-testid="editor-key-secret"]',
    )!;
    await act(async () => setInputValue(secretInput, "tok-replaced-1"));
    expect(latest.keys[0].secret).toBe("tok-replaced-1");

    const cancelRotate = container.querySelector<HTMLButtonElement>(
      '[data-testid="editor-key-cancel-rotate"]',
    )!;
    await act(async () => cancelRotate.click());
    expect(latest.keys[0].secret).toBe("");
    expect(
      container.querySelectorAll('[data-testid="editor-key-hint"]'),
    ).toHaveLength(3);

    // Add a new empty key row and remove the last saved one
    const addBtn = container.querySelector<HTMLButtonElement>(
      '[data-testid="keys-add-row"]',
    )!;
    await act(async () => addBtn.click());
    expect(latest.keys).toHaveLength(4);
    expect(latest.keys[3].id).toBeUndefined();

    const removeButtons = container.querySelectorAll<HTMLButtonElement>(
      '[data-testid="editor-key-remove"]',
    );
    await act(async () => removeButtons[2].click());
    expect(latest.keys).toHaveLength(3);
  });

  it("imports keys through the batch paste dialog with deduplication preview", async () => {
    let latestKeys: DraftServiceKey[] = [];
    await act(async () =>
      root.render(
        <Harness
          initialKeys={[
            {
              clientKey: "draft_1",
              label: "Existing",
              enabled: true,
              secret: "tok-existing-1",
            },
          ]}
          onSnapshot={(snapshot) => {
            latestKeys = snapshot.keys;
          }}
        />,
      ),
    );

    const openBatch = container.querySelector<HTMLButtonElement>(
      '[data-testid="keys-batch-paste"]',
    )!;
    await act(async () => openBatch.click());

    const textarea = document.querySelector<HTMLTextAreaElement>(
      '[data-testid="batch-keys-textarea"]',
    )!;
    await act(async () =>
      setInputValue(
        textarea,
        [
          "",
          "tok-existing-1",
          "tok-batch-1",
          "tok-batch-2",
          "tok-batch-2",
        ].join("\n"),
      ),
    );

    const preview = document.querySelector(
      '[data-testid="batch-keys-preview"]',
    )!;
    expect(preview.textContent).toContain("识别到 2 把可用 Key");
    expect(preview.textContent).toContain("已去重 2 把");

    const confirmBtn = document.querySelector<HTMLButtonElement>(
      '[data-testid="batch-keys-confirm"]',
    )!;
    expect(confirmBtn.textContent).toBe("导入 2 把");
    await act(async () => confirmBtn.click());
    await settleClosedLayer();

    expect(latestKeys).toHaveLength(3);
    expect(latestKeys.slice(1).map((k) => [k.label, k.secret])).toEqual([
      ["", "tok-batch-1"],
      ["", "tok-batch-2"],
    ]);
    expect(notifyMocks.success).toHaveBeenCalledTimes(1);
    expect(
      document.querySelector('[data-testid="batch-keys-dialog"]'),
    ).toBeNull();
  });

  it("splits multi-line paste directly inside an unsaved key input", async () => {
    let latestKeys: DraftServiceKey[] = [];
    await act(async () =>
      root.render(
        <Harness
          initialKeys={[
            {
              clientKey: "draft_1",
              label: "",
              enabled: true,
              secret: "",
            },
          ]}
          onSnapshot={(snapshot) => {
            latestKeys = snapshot.keys;
          }}
        />,
      ),
    );

    const secretInput = container.querySelector<HTMLInputElement>(
      '[data-testid="editor-key-secret"]',
    )!;
    await act(async () => {
      secretInput.dispatchEvent(pasteEvent("tok-pasted-1\ntok-pasted-2"));
    });

    expect(latestKeys.map((k) => [k.label, k.secret])).toEqual([
      ["", "tok-pasted-1"],
      ["", "tok-pasted-2"],
    ]);
    expect(notifyMocks.success).toHaveBeenCalledTimes(1);
  });

  it("displays promoted legacy credential badge and supports cancel after rotate", async () => {
    let latestKeys: DraftServiceKey[] = [];
    await act(async () =>
      root.render(
        <Harness
          initialKeys={[
            {
              clientKey: "legacy_1",
              label: "",
              enabled: true,
              secret: "",
              credentialHint: "…4321",
              keepSingleCredential: true,
            },
          ]}
          onSnapshot={(snapshot) => {
            latestKeys = snapshot.keys;
          }}
        />,
      ),
    );

    expect(
      container.querySelector('[data-testid="editor-key-promoted"]')
        ?.textContent,
    ).toContain("…4321");

    const rotateBtn = container.querySelector<HTMLButtonElement>(
      '[data-testid="editor-key-rotate"]',
    )!;
    await act(async () => rotateBtn.click());
    const secretInput = container.querySelector<HTMLInputElement>(
      '[data-testid="editor-key-secret"]',
    )!;
    await act(async () => setInputValue(secretInput, "tok-new-override"));
    expect(latestKeys[0].secret).toBe("tok-new-override");

    const cancelBtn = container.querySelector<HTMLButtonElement>(
      '[data-testid="editor-key-cancel-rotate"]',
    )!;
    await act(async () => cancelBtn.click());
    expect(latestKeys[0].secret).toBe("");
    expect(latestKeys[0].keepSingleCredential).toBe(true);
    expect(
      container.querySelector('[data-testid="editor-key-promoted"]'),
    ).not.toBeNull();
  });

  it("keeps focus in the label input while typing after focusLatestToken or + Add Key", async () => {
    await act(async () =>
      root.render(
        <Harness
          focusLatestToken={1}
          initialKeys={[
            {
              clientKey: "draft_1",
              label: "",
              enabled: true,
              secret: "",
            },
          ]}
        />,
      ),
    );

    const secretInput = container.querySelector<HTMLInputElement>(
      '[data-testid="editor-key-secret"]',
    )!;
    const labelInput = container.querySelector<HTMLInputElement>(
      '[data-testid="editor-key-label"]',
    )!;
    expect(document.activeElement).toBe(secretInput);

    // Move focus to label input and type multiple characters; focus must stay there.
    await act(async () => {
      labelInput.focus();
    });
    for (const nextValue of ["M", "Ma", "Mai", "Main"]) {
      await act(async () => {
        setInputValue(labelInput, nextValue);
      });
      expect(document.activeElement).toBe(labelInput);
    }
    expect(labelInput.value).toBe("Main");

    // Clicking + Add Key focuses the new secret input once, then lets label keep focus.
    const addBtn = container.querySelector<HTMLButtonElement>(
      '[data-testid="keys-add-row"]',
    )!;
    await act(async () => addBtn.click());
    const secrets = container.querySelectorAll<HTMLInputElement>(
      '[data-testid="editor-key-secret"]',
    );
    const labels = container.querySelectorAll<HTMLInputElement>(
      '[data-testid="editor-key-label"]',
    );
    expect(document.activeElement).toBe(secrets[1]);

    await act(async () => {
      labels[1].focus();
    });
    await act(async () => {
      setInputValue(labels[1], "B");
    });
    expect(document.activeElement).toBe(labels[1]);
    await act(async () => {
      setInputValue(labels[1], "Backup");
    });
    expect(document.activeElement).toBe(labels[1]);
  });

  it("ticks cooldown countdowns down every second and transitions to available when expired", async () => {
    vi.useFakeTimers();
    try {
      const start = new Date("2026-12-18T08:00:00Z");
      vi.setSystemTime(start);
      const cooldownUntil = new Date(start.getTime() + 3_000).toISOString();

      await act(async () =>
        root.render(
          <Harness
            initialKeys={[
              {
                clientKey: "key_cool",
                id: "key_cool",
                label: "Cooling",
                enabled: true,
                secret: "",
                credentialHint: "…8f2a",
                cooldownUntil,
              },
            ]}
          />,
        ),
      );

      expect(container.textContent).toContain("429 · 3s");
      expect(container.textContent).toContain("0 / 1 把 Key 可用");

      await act(async () => {
        await vi.advanceTimersByTimeAsync(1_000);
      });
      expect(container.textContent).toContain("429 · 2s");

      await act(async () => {
        await vi.advanceTimersByTimeAsync(1_000);
      });
      expect(container.textContent).toContain("429 · 1s");

      await act(async () => {
        await vi.advanceTimersByTimeAsync(1_000);
      });
      expect(container.textContent).not.toContain("429 ·");
      expect(container.textContent).toContain("可用");
      expect(container.textContent).toContain("1 / 1 把 Key 可用");
      expect(vi.getTimerCount()).toBe(0);
    } finally {
      vi.useRealTimers();
    }
  });
});
