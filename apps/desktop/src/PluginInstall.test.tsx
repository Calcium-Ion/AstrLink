// @vitest-environment happy-dom

import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { i18n } from "./i18n";
import { settleClosedLayer } from "./lib/test-layer-settle";
import { PluginInstallDialog } from "./PluginInstall";
import { installFailureText } from "./PluginInstallReview";
import type {
  PluginApprovalFinished,
  PluginInstallReview,
} from "./plugin-model";
import { installDialogAnimations } from "./lib/test-dialog-animations";

const mocks = vi.hoisted(() => ({
  previewPluginInstall: vi.fn(),
  installPlugin: vi.fn(),
  openPluginApproval: vi.fn(),
  listenPluginApprovalFinished: vi.fn(),
}));
vi.mock(import("./bridge"), async (importOriginal) => ({
  ...(await importOriginal()),
  ...mocks,
}));

const review: PluginInstallReview = {
  token: "staged",
  expires_at: "2026-12-25T21:00:00Z",
  source: {
    kind: "github",
    repository: "acme/notes",
    url: "https://github.com/acme/notes",
    commit: "1234567890",
  },
  key: "notes",
  name: "Notes",
  version: "1.0.0",
  api_version: 2,
  capabilities: [],
  hooks: [],
  plugin_bytes: 100,
  dependencies: [],
  dependency_bytes: 0,
};

describe("plugin install failures", () => {
  it.each(["en", "zh-CN", "ja"])(
    "renders projected failures cleanly in %s",
    (locale) => {
      const t = i18n.getFixedT(locale);
      const reasons = [
        "repository_not_found",
        "ref_not_found",
        "source_unavailable",
        "too_large",
        "lockfile_unsupported",
        "dependency_unsupported",
        "integrity_failed",
        "registry_unavailable",
        "native_module",
        "incompatible",
        "folder_not_found",
      ];
      for (const reason of reasons) {
        const text = installFailureText({ reason }, t);
        expect(text).toBe(
          i18n.getResource(
            locale,
            "translation",
            `plugins.install.failuresNoDetail.${reason}`,
          ),
        );
        expect(text.trim()).not.toBe("");
        expect(text).not.toMatch(/\(\s*\)|（\s*）|[:：]\s*$|\{\{/);
        expect(installFailureText({ reason, detail: "" }, t)).toBe(text);
        expect(installFailureText({ reason, detail: "sample" }, t)).toContain(
          "sample",
        );
      }
      expect(installFailureText({ reason: "busy" }, t)).toBe(
        t("plugins.install.failures.busy"),
      );
      expect(installFailureText({ reason: "future" }, t)).toBe(
        t("plugins.install.failures.unknown", { reason: "future" }),
      );
    },
  );
});

describe("plugin install confirmation", () => {
  let root: Root;
  let container: HTMLDivElement;
  let cleanup: () => void;
  let finish: (event: PluginApprovalFinished) => void;
  const installed = vi.fn();
  const close = vi.fn();
  const reconcile = vi.fn();
  const event = { id: "second", key: review.key, approved: true };

  beforeEach(() => {
    (
      globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }
    ).IS_REACT_ACT_ENVIRONMENT = true;
    vi.clearAllMocks();
    cleanup = installDialogAnimations();
    container = document.createElement("div");
    document.body.append(container);
    root = createRoot(container);
    mocks.previewPluginInstall.mockResolvedValue(review);
    mocks.installPlugin.mockRejectedValue(
      new Error('{"error":{"code":"approval_pending","id":"second"}}'),
    );
    mocks.listenPluginApprovalFinished.mockImplementation(async (handler) => {
      finish = handler;
      return () => {};
    });
  });

  async function startInstall() {
    await act(async () => {
      root.render(
        <PluginInstallDialog
          link={review.source.url}
          host={null}
          onHostChange={vi.fn()}
          onClose={close}
          onInstalled={installed}
          onReconcile={reconcile}
        />,
      );
    });
    await click("安装");
  }

  async function openWaitingDialog() {
    await startInstall();
    expect(waiting()).not.toBeNull();
  }

  afterEach(async () => {
    await act(async () => root.unmount());
    cleanup();
    container.remove();
  });
  function waiting() {
    return document.querySelector('[data-testid="plugin-install-waiting"]');
  }
  async function click(name: string) {
    const button = [...document.querySelectorAll("button")].find(
      (b) => b.textContent?.trim() === name,
    );
    if (!button) throw new Error("Missing button " + name);
    await act(async () => button.click());
  }

  it("does not accept an unrelated desktop ID when the pending ID is absent", async () => {
    mocks.installPlugin.mockRejectedValueOnce(
      new Error('{"error":{"code":"approval_pending"}}'),
    );
    await openWaitingDialog();
    await act(async () => finish(event));
    expect(installed).not.toHaveBeenCalled();
    expect(waiting()).not.toBeNull();
  });

  it("refreshes a late direct install without dismissing the next dialog", async () => {
    let finishInstall!: () => void;
    mocks.installPlugin.mockReturnValueOnce(
      new Promise((resolve) => {
        finishInstall = () => resolve({ key: review.key });
      }),
    );
    await startInstall();
    await act(async () => root.render(null));
    await settleClosedLayer();
    await openWaitingDialog();
    await act(async () => finishInstall());
    expect(reconcile).toHaveBeenCalledExactlyOnceWith(review.key);
    expect(installed).not.toHaveBeenCalled();
    expect(waiting()).not.toBeNull();
  });

  it.each(["reopen", "reconcile"])(
    "ignores a previous dialog's delayed %s",
    async (stage) => {
      let release!: () => void;
      const delayed = new Promise<void>((resolve) => {
        release = resolve;
      });
      mocks.openPluginApproval.mockImplementationOnce(async () => {
        if (stage === "reopen") await delayed;
        return false;
      });
      if (stage === "reconcile")
        reconcile.mockImplementationOnce(() => delayed);
      await openWaitingDialog();
      await click("打开确认窗口");
      expect(mocks.openPluginApproval).toHaveBeenCalledOnce();
      expect(reconcile).toHaveBeenCalledTimes(stage === "reconcile" ? 1 : 0);
      await act(async () => root.render(null));
      await settleClosedLayer();
      await openWaitingDialog();
      await act(async () => release());
      expect(reconcile).toHaveBeenCalledTimes(stage === "reconcile" ? 1 : 0);
      expect(close).not.toHaveBeenCalled();
      expect(waiting()).not.toBeNull();
    },
  );

  it("ignores earlier decisions for the same key and translates a projected failure", async () => {
    await openWaitingDialog();
    await act(async () => {
      finish({ ...event, id: "first" });
      finish({ ...event, id: "first", approved: false });
    });
    expect(installed).not.toHaveBeenCalled();
    expect(waiting()).not.toBeNull();
    await act(async () =>
      finish({ ...event, error: '{"failure":{"reason":"build_failed"}}' }),
    );
    expect(waiting()).toBeNull();
    expect(document.body.textContent).toContain("构建失败。");
  });

  it("refreshes without claiming success or retrying a consumed token, and surfaces a late failure replay", async () => {
    await openWaitingDialog();
    mocks.openPluginApproval.mockResolvedValueOnce(false);
    await click("打开确认窗口");
    expect(reconcile).toHaveBeenCalledWith(review.key);
    expect(close).not.toHaveBeenCalled();
    expect(installed).not.toHaveBeenCalled();
    expect(waiting()).toBeNull();
    expect(mocks.installPlugin).toHaveBeenCalledOnce();
    // Late replay arriving after openPluginApproval() returned false still displays the failure.
    await act(async () =>
      finish({ ...event, error: '{"failure":{"reason":"too_large"}}' }),
    );
    expect(document.body.textContent).toContain("插件或依赖超出了大小限制。");
  });

  it("consumes a replay during reopen only once", async () => {
    await openWaitingDialog();
    mocks.openPluginApproval.mockImplementationOnce(async () => {
      finish(event);
      finish(event);
      return false;
    });
    await click("打开确认窗口");
    expect(installed).toHaveBeenCalledExactlyOnceWith(review.key);
    expect(reconcile).not.toHaveBeenCalled();
    expect(close).not.toHaveBeenCalled();
    expect(mocks.installPlugin).toHaveBeenCalledOnce();
  });
});
