import { defaultUpdatePreferences } from "./update-model";
import { describe, expect, it } from "vitest";

import {
  DEFAULT_RESPONSE_START_TIMEOUT_SECONDS,
  defaultDesktopToys,
  toysOn,
  defaultTrayPreferences,
  parseSettingsSnapshot,
} from "./preferences-model";

const valid = {
  values: {
    close_behavior: "hide_to_tray",
    autostart: false,
    autostart_hidden: false,
    core_auto_start: true,
    core_auto_recover: true,
    use_system_proxy: true,
    inference_port: 8317,
    inference_listen: "loopback" as const,
    max_concurrent_inspections: 16,
    response_start_timeout_seconds: DEFAULT_RESPONSE_START_TIMEOUT_SECONDS,
    max_request_body_mib: 0,
    theme: "system" as const,
    quota_display_mode: "remaining" as const,
    display_currency: "auto" as const,
    locale: "zh-CN",
    tray: defaultTrayPreferences(),
    hotkeys: { quota_panel: "" },
    updates: defaultUpdatePreferences(),
    desktop_toys: defaultDesktopToys(),
  },
  load_warning: null,
  autostart_actual: false,
  autostart_error: null,
  data_backups: [],
  local_key_storage: null,
};

describe("preferences IPC contract", () => {
  it("strictly parses the complete settings snapshot", () => {
    expect(parseSettingsSnapshot(valid)).toEqual(valid);
  });

  it("defaults old snapshots to unbound and checks the saved shortcut and live status separately", () => {
    const { hotkeys: _, ...legacy } = valid.values;
    expect(
      parseSettingsSnapshot({ ...valid, values: legacy }).values.hotkeys,
    ).toEqual({ quota_panel: "" });
    const shortcut = "ctrl+shift+q";
    const values = { ...valid.values, hotkeys: { quota_panel: shortcut } };
    for (const state of ["pending", "registered", "taken", "unsupported"]) {
      const snapshot = {
        ...valid,
        values,
        quota_panel_hotkey: { shortcut, state },
      };
      expect(parseSettingsSnapshot(snapshot)).toEqual(snapshot);
    }
    for (const quota_panel_hotkey of [
      null,
      {},
      { shortcut, state: "ok" },
      { shortcut, state: "registered", extra: true },
      { shortcut: "alt+q", state: "taken" },
    ]) {
      expect(() =>
        parseSettingsSnapshot({ ...valid, values, quota_panel_hotkey }),
      ).toThrow("$.quota_panel_hotkey");
    }
    for (const hotkeys of [
      null,
      [],
      {},
      { quota_panel: 1 },
      { quota_panel: "", unknown: "" },
    ]) {
      expect(() =>
        parseSettingsSnapshot({ ...valid, values: { ...values, hotkeys } }),
      ).toThrow("$.values.hotkeys");
    }
  });

  it("accepts only canonical global shortcuts", () => {
    const parse = (quota_panel: string) =>
      parseSettingsSnapshot({
        ...valid,
        values: { ...valid.values, hotkeys: { quota_panel } },
      }).values.hotkeys.quota_panel;
    for (const key of [
      "",
      "mod+shift+6",
      "alt+space",
      "ctrl+alt+shift+meta+f12",
      "meta+q",
    ]) {
      expect(parse(key)).toBe(key);
    }
    for (const key of [
      "q",
      "shift+q",
      "ctrl++q",
      "ctrl+ctrl+q",
      "meta+ctrl+q",
      "cmd+q",
      "mod+meta+x",
      "ctrl+shift",
      "alt+f13",
      "Ctrl+Q",
      "ctrl+q ctrl+s",
    ]) {
      expect(() => parse(key)).toThrow("$.values.hotkeys.quota_panel");
    }
  });

  it("requires a boolean preference for hiding on autostart", () => {
    for (const autostart_hidden of [false, true]) {
      expect(
        parseSettingsSnapshot({
          ...valid,
          values: { ...valid.values, autostart_hidden },
        }).values.autostart_hidden,
      ).toBe(autostart_hidden);
    }
    for (const autostart_hidden of [undefined, null, "true", 1]) {
      expect(() =>
        parseSettingsSnapshot({
          ...valid,
          values: { ...valid.values, autostart_hidden },
        }),
      ).toThrow("$.values.autostart_hidden");
    }
  });

  it("validates the desktop toys block", () => {
    const toys = defaultDesktopToys();
    const withToys = (patch: Record<string, unknown>) =>
      parseSettingsSnapshot({
        ...valid,
        values: { ...valid.values, desktop_toys: { ...toys, ...patch } },
      });
    expect(withToys({ level: "lively" }).values.desktop_toys.level).toBe(
      "lively",
    );
    expect(() => withToys({ level: "wild" })).toThrow(
      "$.values.desktop_toys.level",
    );
    expect(
      withToys({ orb: false, pet: { ...toys.pet, size: "large" } }).values
        .desktop_toys,
    ).toMatchObject({ orb: false, status: true, pet: { size: "large" } });
    expect(() => withToys({ pet: { ...toys.pet, size: "huge" } })).toThrow(
      "$.values.desktop_toys.pet.size",
    );
    expect(() => withToys({ status: "on" })).toThrow(
      "$.values.desktop_toys.status",
    );
    expect(() => withToys({ egg_shell: "pink" })).toThrow(
      "$.values.desktop_toys.egg_shell",
    );
    expect(() => withToys({ switched: { pet: true, dock: true } })).toThrow(
      "$.values.desktop_toys.switched.dock",
    );
    expect(() => withToys({ switched: { pet: "off" } })).toThrow(
      "$.values.desktop_toys.switched.pet",
    );
    // Nothing flipped: the big pet is out. Flipped by hand, she stays as set.
    expect(toysOn(withToys({}).values.desktop_toys)).toEqual({ pet: true });
    expect(
      toysOn(withToys({ switched: { pet: false } }).values.desktop_toys),
    ).toEqual({ pet: false });
    expect(
      withToys({ pet: { ...toys.pet, character: "codex" } }).values.desktop_toys
        .pet.character,
    ).toBe("codex");
    expect(() => withToys({ pet: { ...toys.pet, character: "pi" } })).toThrow(
      "$.values.desktop_toys.pet.character",
    );
    expect(toys.pet.click_through).toBe(false);
    expect(toys.pet.hide_on_fullscreen).toBe(true);
    expect(
      withToys({ pet: { ...toys.pet, hide_on_fullscreen: false } }).values
        .desktop_toys.pet.hide_on_fullscreen,
    ).toBe(false);
    expect(() =>
      withToys({ pet: { ...toys.pet, hide_on_fullscreen: "yes" } }),
    ).toThrow("$.values.desktop_toys.pet.hide_on_fullscreen");
    expect(
      withToys({ pet: { ...toys.pet, click_through: true } }).values
        .desktop_toys.pet.click_through,
    ).toBe(true);
    expect(() =>
      withToys({ pet: { ...toys.pet, click_through: "yes" } }),
    ).toThrow("$.values.desktop_toys.pet.click_through");
    expect(() => withToys({ pet: { ...toys.pet, grab: "yes" } })).toThrow(
      "$.values.desktop_toys.pet.grab",
    );
  });

  it("validates the tray section", () => {
    const tray = defaultTrayPreferences();
    const withTray = (patch: Record<string, unknown>) =>
      parseSettingsSnapshot({
        ...valid,
        values: { ...valid.values, tray: { ...tray, ...patch } },
      });
    expect(withTray({ menubar_text: "cost" }).values.tray.menubar_text).toBe(
      "cost",
    );
    expect(withTray({ pages: [] }).values.tray.pages).toEqual([]);
    expect(
      withTray({ pages: ["agent_tools", "records"] }).values.tray.pages,
    ).toEqual(["agent_tools", "records"]);
    expect(() => withTray({ menubar_text: "weather" })).toThrow(
      "$.values.tray.menubar_text",
    );
    expect(() => withTray({ pages: ["records", "records"] })).toThrow(
      "$.values.tray.pages[1]",
    );
    expect(() => withTray({ pages: ["overview"] })).toThrow(
      "$.values.tray.pages[0]",
    );
    expect(() => withTray({ usage: { ...tray.usage, cost: "yes" } })).toThrow(
      "$.values.tray.usage.cost",
    );
    expect(() => withTray({ usage: { ...tray.usage, streak: true } })).toThrow(
      "$.values.tray.usage.streak",
    );
    expect(() => withTray({ extra: 1 })).toThrow("$.values.tray.extra");
    expect(() =>
      parseSettingsSnapshot({
        ...valid,
        values: { ...valid.values, tray: undefined },
      }),
    ).toThrow("$.values.tray");
  });

  it("accepts supported themes and rejects missing or invalid preferences", () => {
    for (const theme of ["system", "light", "dark"]) {
      expect(
        parseSettingsSnapshot({ ...valid, values: { ...valid.values, theme } })
          .values.theme,
      ).toBe(theme);
    }
    for (const theme of [undefined, null, "auto", true]) {
      expect(() =>
        parseSettingsSnapshot({ ...valid, values: { ...valid.values, theme } }),
      ).toThrow("$.values.theme");
    }
  });

  it("accepts both quota display modes and rejects missing or invalid modes", () => {
    for (const quota_display_mode of ["remaining", "used"]) {
      expect(
        parseSettingsSnapshot({
          ...valid,
          values: { ...valid.values, quota_display_mode },
        }).values.quota_display_mode,
      ).toBe(quota_display_mode);
    }
    for (const quota_display_mode of [undefined, null, "available", true]) {
      expect(() =>
        parseSettingsSnapshot({
          ...valid,
          values: { ...valid.values, quota_display_mode },
        }),
      ).toThrow("$.values.quota_display_mode");
    }
  });

  it("accepts auto or an offered display currency", () => {
    for (const display_currency of ["auto", "USD", "CNY", "JPY"]) {
      expect(
        parseSettingsSnapshot({
          ...valid,
          values: { ...valid.values, display_currency },
        }).values.display_currency,
      ).toBe(display_currency);
    }
    for (const display_currency of [undefined, null, "cny", "THB", 1]) {
      expect(() =>
        parseSettingsSnapshot({
          ...valid,
          values: { ...valid.values, display_currency },
        }),
      ).toThrow("$.values.display_currency");
    }
  });

  it("rejects unknown fields and unsafe ports", () => {
    expect(() =>
      parseSettingsSnapshot({
        ...valid,
        values: { ...valid.values, use_system_proxy: "true" },
      }),
    ).toThrow("$.values.use_system_proxy");
    expect(() => parseSettingsSnapshot({ ...valid, surprise: true })).toThrow(
      "$.surprise",
    );
    expect(() =>
      parseSettingsSnapshot({
        ...valid,
        values: { ...valid.values, inference_port: 80 },
      }),
    ).toThrow("$.values.inference_port");
    expect(() =>
      parseSettingsSnapshot({
        ...valid,
        values: { ...valid.values, max_concurrent_inspections: 3 },
      }),
    ).toThrow("$.values.max_concurrent_inspections");
    expect(() =>
      parseSettingsSnapshot({
        ...valid,
        values: { ...valid.values, response_start_timeout_seconds: 86401 },
      }),
    ).toThrow("$.values.response_start_timeout_seconds");
  });

  it("accepts unlimited and shorter response waits independently of the default", () => {
    for (const seconds of [0, 1, 90, 600, 86400]) {
      expect(
        parseSettingsSnapshot({
          ...valid,
          values: { ...valid.values, response_start_timeout_seconds: seconds },
        }).values.response_start_timeout_seconds,
      ).toBe(seconds);
    }
    for (const seconds of [-1, 1.5, 86401, NaN, Infinity, "600", null]) {
      expect(() =>
        parseSettingsSnapshot({
          ...valid,
          values: { ...valid.values, response_start_timeout_seconds: seconds },
        }),
      ).toThrow("$.values.response_start_timeout_seconds");
    }
  });

  it("accepts unlimited and explicit request body limits and rejects invalid values", () => {
    for (const max_request_body_mib of [0, 1, 64, 0xffffffff]) {
      expect(
        parseSettingsSnapshot({
          ...valid,
          values: { ...valid.values, max_request_body_mib },
        }).values.max_request_body_mib,
      ).toBe(max_request_body_mib);
    }
    for (const max_request_body_mib of [
      -1,
      1.5,
      0x100000000,
      NaN,
      Infinity,
      "8",
      null,
      undefined,
    ]) {
      expect(() =>
        parseSettingsSnapshot({
          ...valid,
          values: { ...valid.values, max_request_body_mib },
        }),
      ).toThrow("$.values.max_request_body_mib");
    }
  });

  it("does not invent an OS state when reconciliation failed", () => {
    const parsed = parseSettingsSnapshot({
      ...valid,
      autostart_actual: null,
      autostart_error: "系统 API 不可用",
    });
    expect(parsed.autostart_actual).toBeNull();
    expect(parsed.autostart_error).toBe("系统 API 不可用");
  });

  it("accepts only the known local key storage values", () => {
    for (const local_key_storage of [
      null,
      "keychain",
      "file",
      "keychain_unavailable",
    ] as const) {
      expect(
        parseSettingsSnapshot({ ...valid, local_key_storage })
          .local_key_storage,
      ).toBe(local_key_storage);
    }
    for (const local_key_storage of [undefined, "", "vault", 1]) {
      expect(() =>
        parseSettingsSnapshot({ ...valid, local_key_storage }),
      ).toThrow("$.local_key_storage");
    }
  });

  it("validates reported data-directory backups", () => {
    const file = {
      name: "astrlink.db.bak-20260924",
      size_bytes: 2_147_483_648,
      modified_unix: 1_790_000_000,
    };
    expect(
      parseSettingsSnapshot({ ...valid, data_backups: [file] }).data_backups,
    ).toEqual([file]);
    for (const data_backups of [
      undefined,
      null,
      [{ ...file, size_bytes: -1 }],
      [{ ...file, name: "" }],
      [{ ...file, modified_unix: "yesterday" }],
      [{ ...file, extra: true }],
      Array.from({ length: 101 }, () => file),
    ]) {
      expect(() => parseSettingsSnapshot({ ...valid, data_backups })).toThrow(
        "$.data_backups",
      );
    }
  });
});
