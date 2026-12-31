import { describe, expect, it } from "vitest";

import en from "./locales/en.json";
import ja from "./locales/ja.json";
import zhCN from "./locales/zh-CN.json";
import { i18n } from "./index";

function flattenKeys(value: unknown, prefix = ""): string[] {
  if (typeof value === "string") return prefix ? [prefix] : [];
  if (typeof value !== "object" || value === null || Array.isArray(value)) {
    throw new Error(
      `catalog value at ${prefix || "$"} must be an object or string`,
    );
  }
  return Object.entries(value).flatMap(([key, nested]) =>
    flattenKeys(nested, prefix ? `${prefix}.${key}` : key),
  );
}

describe("i18n catalogs", () => {
  it("formats affected devices and update counts as localized status messages", () => {
    const english = i18n.getFixedT("en");
    expect(english("connect.batch.failed", { count: 1 })).toContain(
      "1 device.",
    );
    expect(english("connect.batch.failed", { count: 3 })).toContain(
      "3 devices.",
    );
    expect(english("connect.updatableCount", { count: 1 })).toContain(
      "1 device",
    );
    expect(
      i18n.getFixedT("ja")("connect.disconnected", { names: "Studio" }),
    ).toBe("Studio との接続が切れます。");
  });
  it("keeps the same keys in every catalog", () => {
    const keys = flattenKeys(en).sort();
    expect(flattenKeys(zhCN).sort()).toEqual(keys);
    expect(flattenKeys(ja).sort()).toEqual(keys);
  });
});
