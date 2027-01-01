// @vitest-environment happy-dom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { browserUpdateSnapshot, type UpdateSnapshot } from "./update-model";
const mocks = vi.hoisted(() => ({
  getAppUpdateHistory: vi.fn(),
  checkAppUpdate: vi.fn(),
  downloadAppUpdate: vi.fn(),
  installAppUpdate: vi.fn(),
  saveUpdatePreferences: vi.fn(),
}));
vi.mock("./update-bridge", () => mocks);
vi.mock("./native-host/core", () => ({ isDesktopHost: () => true }));
vi.mock("./bridge", () => ({ openExternalURL: vi.fn() }));
vi.mock("./LocalClientUpdates", () => ({
  LocalClientUpdates: () => <div data-slot="local-clients" />,
}));
import { About } from "./About";
import { applyLocale } from "./i18n";

describe("About updates", () => {
  let container: HTMLDivElement, root: Root;
  const receive = vi.fn();
  const ready: UpdateSnapshot = {
    ...browserUpdateSnapshot(),
    current_version: "1.0.0",
    development: false,
    configured: true,
    install_supported: true,
    phase: "ready",
    release: {
      version: "1.1.0",
      notes: "New release",
      published_at: null,
      url: "https://github.com/Calcium-Ion/AstrLink/releases/tag/v1.1.0",
    },
  };
  beforeEach(() => {
    vi.clearAllMocks();
    mocks.getAppUpdateHistory.mockResolvedValue([]);
    container = document.createElement("div");
    document.body.append(container);
    root = createRoot(container);
  });
  afterEach(async () => {
    await act(async () => root.unmount());
    container.remove();
  });
  async function render(snapshot = ready, dirty = false) {
    await act(async () =>
      root.render(
        <About
          snapshot={snapshot}
          onSnapshot={receive}
          loadError={null}
          hasUnsavedChanges={() => dirty}
        />,
      ),
    );
  }
  function button(label: string) {
    return Array.from(document.querySelectorAll("button"))
      .reverse()
      .find((b) => b.textContent === label)!;
  }
  it("shows skipped releases newest first and keeps each version's Markdown separate", async () => {
    mocks.getAppUpdateHistory.mockResolvedValue([
      { ...ready.release, version: "1.0.10", notes: "Ten" },
      { ...ready.release, version: "1.0.9", notes: "Nine" },
    ]);
    await render();
    const notes = container.querySelector('[data-slot="release-notes"]')!;
    const sections = Array.from(
      notes.querySelectorAll('[data-slot="collapsible"]'),
    );
    expect(sections.map((item) => item.textContent)).toEqual([
      "v1.1.0New release",
      "v1.0.10Ten",
      "v1.0.9Nine",
    ]);
    await act(async () => sections[1].querySelector("button")!.click());
    expect(sections[1].textContent).toBe("v1.0.10");
    await render({ ...ready, revision: 2, phase: "downloading" });
    expect(mocks.getAppUpdateHistory).toHaveBeenCalledExactlyOnceWith("1.1.0");
    expect(sections[1].textContent).toBe("v1.0.10");
  });
  it("ignores a previous target's late history and allows retrying notes independently", async () => {
    let resolve!: (value: unknown[]) => void;
    const pending = new Promise<unknown[]>((done) => (resolve = done));
    mocks.getAppUpdateHistory
      .mockReturnValueOnce(pending)
      .mockRejectedValueOnce(new Error("offline"));
    await render();
    await render({
      ...ready,
      release: {
        ...ready.release!,
        version: "1.2.0",
        url: "https://github.com/Calcium-Ion/AstrLink/releases/tag/v1.2.0",
        notes: "Updated target",
      },
    });
    await act(async () =>
      resolve([{ ...ready.release, notes: "Stale notes" }]),
    );
    expect(container.textContent).not.toContain("Stale notes");
    expect(container.textContent).toContain("Updated target");
    expect(button("安装并重启").disabled).toBe(false);
    mocks.getAppUpdateHistory.mockResolvedValueOnce([ready.release]);
    await act(async () => button("重试").click());
    expect(container.textContent).toContain("New release");
    expect(mocks.checkAppUpdate).not.toHaveBeenCalled();
  });
  it("requires in-app confirmation before installation and supports cancellation", async () => {
    await render();
    await act(async () => button("安装并重启").click());
    expect(document.querySelector('[role="alertdialog"]')).not.toBeNull();
    expect(mocks.installAppUpdate).not.toHaveBeenCalled();
    await act(async () => button("取消").click());
    expect(mocks.installAppUpdate).not.toHaveBeenCalled();
    mocks.installAppUpdate.mockResolvedValue({ ...ready, phase: "installing" });
    await act(async () => button("安装并重启").click());
    await act(async () => button("安装并重启").click());
    expect(mocks.installAppUpdate).toHaveBeenCalledOnce();
  });
  it("protects unsaved edits and does not offer install for development or deb", async () => {
    await render(ready, true);
    await act(async () => button("安装并重启").click());
    expect(button("安装并重启").disabled).toBe(true);
    await act(async () => button("取消").click());
    await render({ ...ready, install_supported: false, phase: "manual" });
    expect(button("安装并重启")).toBeUndefined();
    expect(button("查看版本与下载")).toBeDefined();
  });
  it("shows download progress and saves update-only preferences", async () => {
    const downloading = {
      ...ready,
      phase: "downloading" as const,
      downloaded_bytes: 5,
      total_bytes: 10,
      download_source: "download_site" as const,
    };
    await render(downloading);
    expect(container.textContent).toContain("官方下载站");
    expect(
      container
        .querySelector('[role="progressbar"]')
        ?.getAttribute("aria-valuenow"),
    ).toBe("50");
    await act(async () =>
      (
        container.querySelector("button[aria-controls]") as HTMLButtonElement
      ).click(),
    );
    mocks.saveUpdatePreferences.mockResolvedValue({
      ...ready,
      preferences: { ...ready.preferences, official_mirror: true },
    });
    await act(async () =>
      (container.querySelector('[role="switch"]') as HTMLButtonElement).click(),
    );
    expect(mocks.saveUpdatePreferences).toHaveBeenCalledWith({
      auto_check: true,
      auto_download: true,
      channel: "stable",
      official_mirror: true,
    });
    expect(receive).toHaveBeenCalled();
  });
  it.each([false, true])(
    "persists idle installation when currently %s",
    async (checked) => {
      const snapshot: UpdateSnapshot = {
        ...ready,
        preferences: { ...ready.preferences, idle_auto_update: checked },
        install_capability: { mode: "unattended", reason: "user_directory" },
      };
      await render(snapshot);
      await act(async () =>
        container
          .querySelector<HTMLButtonElement>("button[aria-controls]")!
          .click(),
      );
      const label = Array.from(container.querySelectorAll("label")).find(
        (el) => el.textContent === "空闲时自动安装更新",
      )!;
      const toggle = label.control as HTMLButtonElement;
      expect(toggle.disabled).toBe(false);
      expect(toggle.getAttribute("aria-checked")).toBe(String(checked));
      mocks.saveUpdatePreferences.mockResolvedValue(snapshot);
      await act(async () => toggle.click());
      expect(mocks.saveUpdatePreferences).toHaveBeenCalledWith({
        ...snapshot.preferences,
        idle_auto_update: !checked,
      });
    },
  );
  it.each(["manual_only", "local_auth_required"] as const)(
    "explains %s and prevents opting in",
    async (mode) => {
      await render({ ...ready, install_capability: { mode, reason: "test" } });
      await act(async () =>
        container
          .querySelector<HTMLButtonElement>("button[aria-controls]")!
          .click(),
      );
      const label = Array.from(container.querySelectorAll("label")).find(
        (el) => el.textContent === "空闲时自动安装更新",
      )!;
      const toggle = label.control as HTMLButtonElement;
      expect(toggle.disabled).toBe(true);
      expect(container.textContent).toContain(
        mode === "local_auth_required"
          ? "需要本机管理员授权"
          : "不支持自动安装",
      );
      expect(toggle.getAttribute("aria-checked")).toBe("false");
      await act(async () => toggle.click());
      expect(mocks.saveUpdatePreferences).not.toHaveBeenCalled();
    },
  );
  it("holds retries until GitHub's rate limit lifts", async () => {
    vi.useFakeTimers({ toFake: ["Date", "setInterval", "clearInterval"] });
    try {
      vi.setSystemTime(Date.parse("2026-10-07T04:00:00Z"));
      const limited: UpdateSnapshot = {
        ...ready,
        phase: "error",
        error_code: "rate_limit",
        error_detail: "GitHub HTTP 403 Forbidden; 0 of 60 requests left",
        retry_at: "2026-10-07T04:01:30Z",
      };
      await render(limited);
      expect(button("重试").disabled).toBe(true);
      expect(
        container.querySelector('button[aria-label="检查更新"]'),
      ).toHaveProperty("disabled", true);
      expect(container.textContent).toContain("2分钟后可以再次检查。");
      await act(async () => vi.advanceTimersByTime(60_000));
      expect(container.textContent).toContain("30秒钟后可以再次检查。");
      await act(async () => vi.advanceTimersByTime(30_000));
      expect(container.textContent).not.toContain("可以再次检查");
      mocks.checkAppUpdate.mockResolvedValue(ready);
      await act(async () => button("重试").click());
      expect(mocks.checkAppUpdate).toHaveBeenCalledOnce();
    } finally {
      vi.useRealTimers();
    }
  });
  it("offers the official mirror while GitHub's rate limit holds checks", async () => {
    const limited: UpdateSnapshot = {
      ...ready,
      phase: "error",
      release: null,
      error_code: "rate_limit",
      error_detail: "GitHub HTTP 403 Forbidden; 0 of 60 requests left",
      retry_at: new Date(Date.now() + 30 * 60_000).toISOString(),
    };
    const mirrored = {
      ...limited,
      preferences: { ...limited.preferences, official_mirror: true },
    };
    mocks.saveUpdatePreferences.mockResolvedValue(mirrored);
    mocks.checkAppUpdate.mockResolvedValue({
      ...mirrored,
      phase: "up_to_date",
      error_code: null,
      error_detail: null,
      retry_at: null,
    });
    await render(limited);
    expect(button("检查更新").disabled).toBe(true);
    expect(button("改用官方镜像源").disabled).toBe(false);
    await act(async () => button("改用官方镜像源").click());
    expect(mocks.saveUpdatePreferences).toHaveBeenCalledWith({
      ...limited.preferences,
      official_mirror: true,
    });
    expect(mocks.checkAppUpdate).toHaveBeenCalledOnce();
    expect(
      mocks.saveUpdatePreferences.mock.invocationCallOrder[0],
    ).toBeLessThan(mocks.checkAppUpdate.mock.invocationCallOrder[0]);
    expect(receive).toHaveBeenLastCalledWith(
      expect.objectContaining({ phase: "up_to_date" }),
    );
    await render(mirrored);
    expect(button("改用官方镜像源")).toBeUndefined();
  });
  it("reports command failures and retries checks", async () => {
    mocks.checkAppUpdate.mockRejectedValue(new Error("offline"));
    await render({ ...ready, phase: "idle", release: null });
    await act(async () => button("检查更新").click());
    expect(container.textContent).toContain("offline");
    mocks.checkAppUpdate.mockResolvedValue({
      ...ready,
      phase: "up_to_date",
      release: null,
    });
    await act(async () => button("检查更新").click());
    expect(mocks.checkAppUpdate).toHaveBeenCalledTimes(2);
  });
  it("allows an interrupted automatic download to be retried immediately", async () => {
    await render({
      ...ready,
      phase: "error",
      error_code: "download",
      error_detail: "Connection interrupted",
    });
    expect(container.textContent).toContain("下载失败");
    expect(button("重试").disabled).toBe(false);
    expect(button("查看版本与下载")).toBeDefined();
    mocks.downloadAppUpdate.mockResolvedValue(ready);
    await act(async () => button("重试").click());
    expect(mocks.downloadAppUpdate).toHaveBeenCalledExactlyOnceWith();
    expect(mocks.checkAppUpdate).not.toHaveBeenCalled();
    expect(receive).toHaveBeenLastCalledWith(ready);
  });

  it.each([
    {
      official_mirror: false,
      source: "download_site",
      label: "使用官方源重试",
    },
    { official_mirror: true, source: "github", label: "使用 GitHub 重试" },
  ])(
    "offers a one-time retry via $source without changing settings",
    async ({ official_mirror, source, label }) => {
      const preferences = { ...ready.preferences, official_mirror };
      for (const error_code of ["download", "verification"]) {
        await render({ ...ready, preferences, phase: "error", error_code });
        expect(button("重试").disabled).toBe(false);
        expect(button(label).disabled).toBe(false);
        expect(
          button(official_mirror ? "使用官方源重试" : "使用 GitHub 重试"),
        ).toBeUndefined();
      }
      const downloaded = { ...ready, preferences };
      mocks.downloadAppUpdate.mockResolvedValue(downloaded);
      await act(async () => button(label).click());
      expect(mocks.downloadAppUpdate).toHaveBeenCalledExactlyOnceWith(source);
      expect(mocks.checkAppUpdate).not.toHaveBeenCalled();
      expect(mocks.saveUpdatePreferences).not.toHaveBeenCalled();
      expect(receive).toHaveBeenLastCalledWith(downloaded);
    },
  );

  it("only offers another source for a failed package download the app can repeat", async () => {
    const failed: UpdateSnapshot = {
      ...ready,
      phase: "error",
      error_code: "download",
    };
    for (const snapshot of [
      { ...failed, release: null },
      { ...failed, install_supported: false },
      { ...failed, error_code: "install" },
      { ...failed, error_code: "network" },
      { ...ready, phase: "available" as const },
    ]) {
      await render(snapshot);
      expect(button("使用官方源重试")).toBeUndefined();
      expect(button("使用 GitHub 重试")).toBeUndefined();
    }
  });

  it("leaves scrolling to the page scrollport", async () => {
    await render();
    await act(async () =>
      (
        container.querySelector("button[aria-controls]") as HTMLButtonElement
      ).click(),
    );
    const page = container.querySelector('[data-slot="about-workspace"]')!;
    expect(page.className).toContain("overflow-y-auto");
    // A nested overscroll-contained box stops the wheel even when it has
    // nothing to scroll, so the page would not move under the pointer.
    expect(page.querySelector('[class*="overscroll-"]')).toBeNull();
  });

  it("shows only the active language section of bilingual release notes and updates on locale change", async () => {
    const bilingual = [
      "## 中文",
      "",
      "中文更新日志",
      "",
      "## English",
      "",
      "English changelog",
    ].join("\n");
    const historyBilingual = [
      "## 中文",
      "",
      "跳过版本中文",
      "",
      "## English",
      "",
      "Skipped English",
    ].join("\n");
    mocks.getAppUpdateHistory.mockResolvedValue([
      { ...ready.release!, version: "1.0.9", notes: historyBilingual },
    ]);
    try {
      await act(async () => {
        await applyLocale("zh-CN");
      });
      await render({
        ...ready,
        release: { ...ready.release!, notes: bilingual },
      });
      const notes = container.querySelector('[data-slot="release-notes"]')!;
      expect(notes.textContent).toContain("中文更新日志");
      expect(notes.textContent).toContain("跳过版本中文");
      expect(notes.textContent).not.toContain("English changelog");
      expect(notes.textContent).not.toContain("Skipped English");

      await act(async () => {
        await applyLocale("en");
      });
      expect(notes.textContent).toContain("English changelog");
      expect(notes.textContent).toContain("Skipped English");
      expect(notes.textContent).not.toContain("中文更新日志");
      expect(notes.textContent).not.toContain("跳过版本中文");
    } finally {
      await act(async () => {
        await applyLocale("zh-CN");
      });
    }
  });
});
