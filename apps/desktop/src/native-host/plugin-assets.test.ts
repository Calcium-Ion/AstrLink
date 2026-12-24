// @vitest-environment happy-dom
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import {
  pluginAssetURL,
  pluginForBlob,
  releasePluginURL,
} from "./plugin-assets";

const call = vi.hoisted(() => vi.fn());
vi.mock("./runtime", () => ({ call }));

const content = "define();\n//# sourceMappingURL=client.js.map\n";
let blobs: Blob[];
beforeEach(() => {
  call.mockReset();
  blobs = [];
  vi.spyOn(URL, "createObjectURL").mockImplementation((blob) => {
    blobs.push(blob as Blob);
    return "blob:test-" + blobs.length;
  });
  vi.spyOn(URL, "revokeObjectURL").mockImplementation(() => {});
});
afterEach(() => {
  window.dispatchEvent(new Event("pagehide"));
  vi.restoreAllMocks();
});

it("loads a script and its source map through the approved asset RPC", async () => {
  call
    .mockResolvedValueOnce({ content, mimeType: "text/javascript" })
    .mockResolvedValueOnce({ content: "{}", mimeType: "application/json" });
  const url = await pluginAssetURL("notes", "v1");
  expect(call.mock.calls).toEqual(
    ["client.js", "client.js.map"].map((file) => [
      "plugin.asset",
      { key: "notes", version: "v1", file },
    ]),
  );
  expect(blobs.map((blob) => blob.type)).toEqual([
    "application/json",
    "text/javascript",
  ]);
  expect(await blobs[1].text()).toContain("sourceMappingURL=blob:test-1");
  expect(pluginForBlob(url)).toBe("notes");
  releasePluginURL(url);
  releasePluginURL(url);
  expect(pluginForBlob(url)).toBeNull();
  expect(URL.revokeObjectURL).toHaveBeenCalledTimes(2);
  expect(URL.revokeObjectURL).toHaveBeenCalledWith(url);
  expect(URL.revokeObjectURL).toHaveBeenCalledWith("blob:test-1");
});

it("tolerates absent source maps and releases live URLs on page teardown", async () => {
  call
    .mockResolvedValueOnce({ content, mimeType: "text/javascript" })
    .mockRejectedValueOnce(new Error("missing"));
  const url = await pluginAssetURL("notes", "v2");
  expect(await blobs[0].text()).toBe("define();\n");
  window.dispatchEvent(new Event("pagehide"));
  expect(URL.revokeObjectURL).toHaveBeenCalledWith(url);
  expect(pluginForBlob(url)).toBeNull();
});

it("never creates an executable URL after rejection", async () => {
  call.mockRejectedValueOnce(new Error("unauthorized"));
  await expect(pluginAssetURL("key", "v1")).rejects.toThrow("unauthorized");
  expect(blobs).toHaveLength(0);
});
