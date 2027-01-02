// @vitest-environment happy-dom

import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { PetVisibility } from "../native-host/bindings";
import { formatMoment } from "../format-time";
import {
  defaultDesktopToys,
  defaultTrayPreferences,
  toysOn,
  type DesktopToysPreferences,
} from "../preferences-model";
import { defaultUpdatePreferences } from "../update-model";

const bridge = vi.hoisted(() => ({
  getPreferences: vi.fn(),
  getPetVisibility: vi.fn(),
  listenPetVisibilityChanged: vi.fn(),
  resumeDesktopPet: vi.fn(),
  updateDesktopToys: vi.fn(),
}));
vi.mock("../bridge", () => bridge);

// The body draws on a canvas; here it only shows what it was given.
vi.mock("./DesktopToysSettings", () => ({
  DesktopToysSettings: ({
    value,
    disabled,
    onChange,
  }: {
    value: DesktopToysPreferences;
    disabled: boolean;
    onChange: (next: DesktopToysPreferences) => void;
  }) => (
    <button
      data-pet={String(toysOn(value).pet)}
      disabled={disabled}
      onClick={() =>
        onChange({ ...value, switched: { pet: !toysOn(value).pet } })
      }
      type="button"
    >
      pet
    </button>
  ),
}));

import { DesktopToysPage } from "./DesktopToysPage";

const snapshot = (toys = defaultDesktopToys()) => ({
  values: {
    close_behavior: "hide_to_tray" as const,
    autostart: false,
    autostart_hidden: false,
    core_auto_start: true,
    core_auto_recover: true,
    use_system_proxy: true,
    inference_port: 9000,
    inference_listen: "loopback" as const,
    max_concurrent_inspections: 16,
    response_start_timeout_seconds: 0,
    max_request_body_mib: 0,
    theme: "system" as const,
    quota_display_mode: "remaining" as const,
    display_currency: "auto" as const,
    locale: "zh-CN" as const,
    tray: defaultTrayPreferences(),
    updates: defaultUpdatePreferences(),
    desktop_toys: toys,
  },
  load_warning: null,
  autostart_actual: false,
  autostart_error: null,
  data_backups: [],
  local_key_storage: null,
});

describe("DesktopToysPage", () => {
  let container: HTMLDivElement;
  let root: Root;
  const visible = { hidden_until: 0, fullscreen: false };
  let changed: (next: PetVisibility) => void;

  beforeEach(() => {
    bridge.getPreferences.mockReset().mockResolvedValue(snapshot());
    bridge.getPetVisibility.mockReset().mockResolvedValue(visible);
    bridge.resumeDesktopPet.mockReset().mockResolvedValue(visible);
    bridge.listenPetVisibilityChanged
      .mockReset()
      .mockImplementation(async (listener) => {
        changed = listener;
        return vi.fn();
      });
    bridge.updateDesktopToys.mockReset();
    container = document.createElement("div");
    document.body.append(container);
    root = createRoot(container);
  });

  afterEach(async () => {
    await act(async () => root.unmount());
    container.remove();
  });

  const render = () =>
    act(async () => {
      root.render(<DesktopToysPage />);
    });
  const toggle = () =>
    container.querySelector<HTMLButtonElement>("[data-pet]")!;
  const resume = () =>
    container.querySelector<HTMLButtonElement>("header button");

  it("cancels a timed hide without rewriting the pet switch", async () => {
    const until = Date.now() + 30 * 60_000;
    bridge.getPetVisibility.mockResolvedValue({
      ...visible,
      hidden_until: until,
    });
    await render();
    expect(toggle().dataset.pet).toBe("true");
    expect(container.textContent).toContain(formatMoment(until));
    expect(resume()?.textContent).toBe("立即显示");
    await act(async () => resume()!.click());
    expect(bridge.resumeDesktopPet).toHaveBeenCalledOnce();
    expect(bridge.updateDesktopToys).not.toHaveBeenCalled();
    expect(resume()).toBeNull();
    expect(container.querySelector('[role="status"]')).toBeNull();
  });

  it("keeps a live menu change over a stale initial read and respects fullscreen", async () => {
    let resolve!: (value: PetVisibility) => void;
    bridge.getPetVisibility.mockReturnValue(
      new Promise<PetVisibility>((done) => {
        resolve = done;
      }),
    );
    await render();
    await act(async () => {
      changed({ hidden_until: Date.now() + 60_000, fullscreen: true });
      resolve(visible);
    });
    expect(resume()?.textContent).toBe("取消定时隐藏");
    bridge.resumeDesktopPet.mockResolvedValue({ ...visible, fullscreen: true });
    await act(async () => resume()!.click());
    expect(resume()).toBeNull();
    expect(container.textContent).toContain("全屏时已自动隐藏");
    await act(async () => changed(visible));
    expect(container.querySelector('[role="status"]')).toBeNull();
  });

  it("keeps the timer available after a failed resume and clears it on expiry", async () => {
    await render();
    await act(async () =>
      changed({ ...visible, hidden_until: Date.now() + 60_000 }),
    );
    bridge.resumeDesktopPet.mockRejectedValue(new Error("resume failed"));
    await act(async () => resume()!.click());
    expect(container.textContent).toContain("resume failed");
    expect(resume()?.disabled).toBe(false);
    await act(async () => changed(visible));
    expect(resume()).toBeNull();
  });

  it("is its own page, named for the pets", async () => {
    await render();
    expect(container.querySelector("h1")?.textContent).toBe("桌宠");
    expect(container.textContent).not.toContain("小人");
    expect(toggle().dataset.pet).toBe("true");
  });

  it("saves a change on its own and keeps what the host saved", async () => {
    await render();
    const saved = {
      ...defaultDesktopToys(),
      switched: { pet: false },
    };
    bridge.updateDesktopToys.mockResolvedValue(snapshot(saved));
    await act(async () => toggle().click());
    expect(bridge.updateDesktopToys).toHaveBeenCalledWith(saved);
    expect(toggle().dataset.pet).toBe("false");
    expect(container.querySelector('[role="status"]')).toBeNull();
  });

  it("puts the old value back and says why when saving fails", async () => {
    await render();
    bridge.updateDesktopToys.mockRejectedValue(new Error("disk full"));
    await act(async () => toggle().click());
    expect(toggle().dataset.pet).toBe("true");
    expect(container.textContent).toContain("disk full");
    expect(toggle().disabled).toBe(false);
  });
});
