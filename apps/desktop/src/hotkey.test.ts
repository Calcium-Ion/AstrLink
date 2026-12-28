// @vitest-environment happy-dom

import { describe, expect, it } from "vitest";
import { formatHotkey, recordHotkey } from "./hotkey";

describe("desktop shortcuts", () => {
  it("labels the primary and platform modifiers for the current desktop", () => {
    expect(formatHotkey("mod+shift+q", "macos")).toBe("Cmd+Shift+Q");
    expect(formatHotkey("mod+shift+q", "windows")).toBe("Ctrl+Shift+Q");
    expect(formatHotkey("alt+meta+space", "macos")).toBe("Option+Cmd+Space");
    expect(formatHotkey("meta+f12", "windows")).toBe("Win+F12");
    expect(formatHotkey("meta+1", "linux")).toBe("Super+1");
  });

  it("uses ANSI positions for Carbon and the logical letter on other desktop layouts", () => {
    const stroke = new KeyboardEvent("keydown", {
      key: "z",
      code: "KeyY",
      ctrlKey: true,
    });
    expect(recordHotkey(stroke, "macos")).toBe("ctrl+y");
    expect(recordHotkey(stroke, "windows")).toBe("ctrl+z");
    expect(recordHotkey(stroke, "linux")).toBe("ctrl+z");
    const option = new KeyboardEvent("keydown", {
      key: "Dead",
      code: "KeyE",
      altKey: true,
      metaKey: true,
    });
    expect(recordHotkey(option, "macos")).toBe("alt+meta+e");
  });

  it("does not silently turn keypad keys into number-row keys", () => {
    const keypad = new KeyboardEvent("keydown", {
      key: "1",
      code: "Numpad1",
      ctrlKey: true,
    });
    expect(recordHotkey(keypad, "linux")).toBeNull();
  });
});
