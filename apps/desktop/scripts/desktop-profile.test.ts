import { expect, it } from "vitest";
import {
  desktopProfile,
  linkerFlags,
  projectConfig,
} from "./desktop-profile.mjs";
import { readFileSync } from "node:fs";

it("keeps production and isolated storage, app and update identities distinct", () => {
  const yaml = readFileSync("nsgo.yaml", "utf8").replaceAll("\r\n", "\n");
  const key = Buffer.alloc(32, 1).toString("base64");
  const env = {
    MYGO_UPDATER_PUBLIC_KEY: key,
    ASTRLINK_DEV_URL: "https://bad.invalid",
  };
  const prod = desktopProfile(false, env),
    dev = desktopProfile(true, env);
  expect(prod).toMatchObject({
    nativeID: "com.astrlink.desktop",
    dataDirID: "com.astrlink.desktop",
    urlScheme: "astrlink",
    devURL: "",
    updatesEnabled: true,
    embeddedAssets: true,
  });
  expect(dev).toMatchObject({
    nativeID: "com.astrlink.desktop.dev",
    dataDirID: "com.astrlink.desktop.isolated",
    appGroup: "7XWQYGN832.com.astrlink.desktop.isolated",
    urlScheme: "astrlink-isolated",
    updatesEnabled: false,
    publicKey: "",
    embeddedAssets: false,
    devURL: "http://127.0.0.1:1420",
  });
  expect(linkerFlags(prod)).toContain("updates.publicKey=" + key);
  expect(linkerFlags(dev)).toContain("buildinfo.productName=AstrLink Dev'");
  expect(projectConfig(yaml, prod)).toContain("tags: [astrlink_assets]");
  expect(projectConfig(yaml, dev)).not.toContain("astrlink_assets");
  expect(projectConfig(yaml, dev)).toContain("icons/dev/icon.png");
  expect(() =>
    desktopProfile(false, { MYGO_UPDATER_PUBLIC_KEY: "' -X" }),
  ).toThrow();
});
