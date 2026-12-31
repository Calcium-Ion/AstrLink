import { afterEach, expect, it, vi } from "vitest";
import { EditorActivity, updateProbeDirty } from "./update-edits";

afterEach(() => vi.useRealTimers());
it("combines independent editors and fails closed until acknowledged", async () => {
  const report = vi.fn().mockResolvedValue(undefined);
  const activity = new EditorActivity(report);
  expect(updateProbeDirty("main")).toBe(true);
  const stop = activity.watch();
  expect(updateProbeDirty("main")).toBe(true);
  await Promise.resolve();
  expect(updateProbeDirty("main")).toBe(false);
  for (const editor of ["safety", "plugins", "roles"])
    activity.source(editor)(true);
  await Promise.resolve();
  activity.source("safety")(false);
  activity.source("roles")(false);
  expect(activity.has("plugins")).toBe(true);
  expect(report).toHaveBeenLastCalledWith(true);
  activity.source("plugins")(false);
  expect(updateProbeDirty("main")).toBe(true);
  await Promise.resolve();
  expect(updateProbeDirty("main")).toBe(false);
  stop();
  expect(updateProbeDirty("main")).toBe(true);
});
it("retries a rejected report and serializes subsequent edits", async () => {
  vi.useFakeTimers();
  let resolve!: () => void;
  const pending = new Promise<void>((done) => {
    resolve = done;
  });
  const report = vi
    .fn()
    .mockRejectedValueOnce(new Error("offline"))
    .mockReturnValueOnce(pending)
    .mockResolvedValue(undefined);
  const activity = new EditorActivity(report);
  const stop = activity.watch();
  await vi.advanceTimersByTimeAsync(500);
  expect(report).toHaveBeenCalledTimes(2);
  expect(updateProbeDirty("main")).toBe(true);
  activity.source("roles")(true);
  expect(report).toHaveBeenCalledTimes(2);
  resolve();
  await Promise.resolve();
  expect(report).toHaveBeenLastCalledWith(true);
  stop();
});
