import { describe, expect, it } from "vitest";
import {
  browserUpdateSnapshot,
  localizeReleaseNotes,
  parseUpdateHistory,
  parseUpdatePreferences,
  parseUpdateSnapshot,
  updateBusy,
  updateNotice,
  updateRetryWait,
} from "./update-model";

describe("update IPC", () => {
  it("validates every skipped release before displaying the history", () => {
    const release = {
      version: "1.2.0",
      notes: "Changes",
      published_at: null,
      url: "https://github.com/Calcium-Ion/AstrLink/releases/tag/v1.2.0",
    };
    expect(parseUpdateHistory([release])).toEqual([release]);
    expect(() => parseUpdateHistory(null)).toThrow();
    expect(() =>
      parseUpdateHistory([release, { ...release, notes: 1 }]),
    ).toThrow();
    expect(() =>
      parseUpdateHistory([{ ...release, url: "https://example.org" }]),
    ).toThrow();
  });
  it("accepts browser snapshots and optional download lengths", () => {
    const value = browserUpdateSnapshot();
    expect(parseUpdateSnapshot(value)).toEqual(value);
    expect(() =>
      parseUpdateSnapshot({
        ...value,
        install_capability: { ...value.install_capability, unexpected: true },
      }),
    ).toThrow();
    expect(updateBusy({ ...value, phase: "downloading" })).toBe(true);
    expect(updateBusy({ ...value, phase: "ready" })).toBe(false);
  });
  it("preserves the idle policy and install capability in desktop snapshots", () => {
    const base = browserUpdateSnapshot();
    const value = {
      ...base,
      preferences: { ...base.preferences, idle_auto_update: true },
      install_capability: { mode: "unattended", reason: "app_bundle" },
    };
    expect(parseUpdateSnapshot(value)).toEqual(value);
    expect(() =>
      parseUpdatePreferences({ ...value.preferences, idle_auto_update: "yes" }),
    ).toThrow();
    expect(() =>
      parseUpdatePreferences({ ...value.preferences, unexpected: true }),
    ).toThrow();
    expect(() =>
      parseUpdateSnapshot({ ...value, install_capability: { mode: "auto" } }),
    ).toThrow();
  });
  it("rejects malformed states, preferences and external release URLs", () => {
    for (const patch of [
      { phase: "done" },
      { downloaded_bytes: -1 },
      { total_bytes: "100" },
      { revision: NaN },
      { configured: 1 },
      { error_code: undefined },
      { latest_version: 123 },
      { retry_at: undefined },
      { retry_at: 60 },
    ]) {
      expect(() =>
        parseUpdateSnapshot({ ...browserUpdateSnapshot(), ...patch }),
      ).toThrow();
    }
    expect(() =>
      parseUpdatePreferences({
        auto_check: true,
        auto_download: true,
        channel: "nightly",
        official_mirror: false,
      }),
    ).toThrow();
    expect(() =>
      parseUpdatePreferences({
        auto_check: true,
        auto_download: true,
        channel: "stable",
        official_mirror: "yes",
      }),
    ).toThrow();
    expect(() =>
      parseUpdateSnapshot({
        ...browserUpdateSnapshot(),
        release: {
          version: "2.0.0",
          notes: "",
          published_at: null,
          url: "https://example.com/installer",
        },
      }),
    ).toThrow();
  });
  it("keeps the checked latest version even when no installation is needed", () => {
    const value = {
      ...browserUpdateSnapshot(),
      phase: "up_to_date" as const,
      current_version: "1.2.0",
      latest_version: "1.1.0",
    };
    expect(parseUpdateSnapshot(value).latest_version).toBe("1.1.0");
    expect(
      parseUpdateSnapshot({ ...value, latest_version: undefined })
        .latest_version,
    ).toBeNull();
  });
  it("only announces update states that wait on the operator", () => {
    const release = {
      version: "1.1.0",
      notes: "",
      published_at: null,
      url: "https://github.com/Calcium-Ion/AstrLink/releases/tag/v1.1.0",
    };
    const base = { ...browserUpdateSnapshot(), release };
    const manualDownload = {
      ...base.preferences,
      auto_download: false,
    };
    expect(updateNotice({ ...base, phase: "available" })).toBeNull();
    expect(
      updateNotice({
        ...base,
        phase: "available",
        preferences: manualDownload,
      }),
    ).toBe("available");
    expect(updateNotice({ ...base, phase: "manual" })).toBe("manual");
    expect(updateNotice({ ...base, phase: "ready" })).toBe("ready");
    expect(updateNotice({ ...base, phase: "error" })).toBe("error");
    expect(updateNotice({ ...base, phase: "error", release: null })).toBeNull();
    expect(updateNotice({ ...base, phase: "downloading" })).toBeNull();
    expect(updateNotice({ ...base, phase: "ready", release: null })).toBeNull();
  });
  it("counts whole seconds until the host accepts another check", () => {
    const now = Date.parse("2026-10-07T04:00:00Z");
    const at = (retry_at: string | null) =>
      updateRetryWait({ ...browserUpdateSnapshot(), retry_at }, now);
    expect(at(null)).toBe(0);
    expect(at("invalid")).toBe(0);
    expect(at("2026-10-07T03:59:59Z")).toBe(0);
    expect(at("2026-10-07T04:00:00.200Z")).toBe(1);
    expect(at("2026-10-07T04:12:17Z")).toBe(737);
  });
});

describe("localizeReleaseNotes", () => {
  const bilingual = [
    "## 中文",
    "",
    "### 新功能",
    "",
    "* 新增 CLI 更新本地客户端",
    "",
    "## English",
    "",
    "### Features",
    "",
    "* Added CLI local client updater",
    "",
    "---",
    "",
    "[官网 / Website](https://astrlink.com/) · [v0.3.20...v0.3.21](https://github.com/Calcium-Ion/AstrLink/compare/v0.3.20...v0.3.21)",
  ].join("\n");

  it("picks only the Chinese section for zh-CN while keeping the shared footer", () => {
    const zh = localizeReleaseNotes(bilingual, "zh-CN");
    expect(zh).toContain("### 新功能");
    expect(zh).toContain("新增 CLI 更新本地客户端");
    expect(zh).toContain("[v0.3.20...v0.3.21]");
    expect(zh).not.toContain("## 中文");
    expect(zh).not.toContain("## English");
    expect(zh).not.toContain("Added CLI local client updater");
  });

  it("picks only the English section for en and falls back to English for ja when Japanese is absent", () => {
    for (const locale of ["en", "ja"]) {
      const out = localizeReleaseNotes(bilingual, locale);
      expect(out).toContain("### Features");
      expect(out).toContain("Added CLI local client updater");
      expect(out).toContain("[v0.3.20...v0.3.21]");
      expect(out).not.toContain("## 中文");
      expect(out).not.toContain("## English");
      expect(out).not.toContain("新增 CLI 更新本地客户端");
    }
  });

  it("picks Japanese when a Japanese section is present", () => {
    const trilingual = [
      "## 中文",
      "中文内容",
      "## English",
      "English content",
      "## 日本語",
      "日本語の内容",
    ].join("\n");
    expect(localizeReleaseNotes(trilingual, "ja")).toBe("日本語の内容");
  });

  it("ignores headings and rules inside fenced code blocks and preserves preamble", () => {
    const withCode = [
      "> [!NOTE] Upgrade notice",
      "",
      "## 中文",
      "```markdown",
      "## English",
      "---",
      "```",
      "真正中文说明",
      "",
      "---",
      "",
      "## English",
      "Real English notes",
    ].join("\n");
    const zh = localizeReleaseNotes(withCode, "zh-CN");
    expect(zh).toContain("> [!NOTE] Upgrade notice");
    expect(zh).toContain("```markdown\n## English\n---\n```");
    expect(zh).toContain("真正中文说明");
    expect(zh).not.toContain("Real English notes");
    expect(zh.endsWith("---")).toBe(false);
  });

  it("preserves trailing non-language sections after the footer and leaves single-language notes untouched", () => {
    const withTrailing = `${bilingual}\n\n## What's Changed\n* fix: something`;
    const zh = localizeReleaseNotes(withTrailing, "zh-CN");
    expect(zh).toContain("新增 CLI 更新本地客户端");
    expect(zh).toContain("## What's Changed");
    expect(zh).not.toContain("Added CLI local client updater");

    const plain = "## What's Changed\n* chore: bump dep";
    expect(localizeReleaseNotes(plain, "zh-CN")).toBe(plain);
    expect(localizeReleaseNotes("   ", "zh-CN")).toBe("");
  });
});
