import {
  useId,
  useRef,
  useState,
  type KeyboardEvent,
  type ReactNode,
} from "react";

import { SettingRow } from "@/components/SettingRow";
import { Button } from "@/components/ui/button";
import { formatHotkey, recordHotkey } from "@/hotkey";
import { useT } from "@/i18n";
import { getDesktopPlatform } from "@/window-chrome";

/** Capture keys only while the record button is focused. Tab always leaves. */
export function ShortcutRecorder({
  label,
  hint,
  disabled,
  value,
  onChange,
}: {
  label: string;
  hint: ReactNode;
  disabled: boolean;
  value: string;
  onChange: (shortcut: string) => void;
}) {
  const t = useT();
  const id = useId();
  const button = useRef<HTMLButtonElement>(null);
  const [recording, setRecording] = useState(false);
  const [invalid, setInvalid] = useState(false);
  const platform = getDesktopPlatform();
  const display = recording
    ? t("settings.shortcutRecording")
    : value
      ? formatHotkey(value, platform)
      : t("common.disabled");

  function finish(next = value) {
    setRecording(false);
    setInvalid(false);
    if (!disabled && next !== value) onChange(next);
  }

  function keyDown(event: KeyboardEvent<HTMLButtonElement>) {
    if (event.key === "Tab" || disabled) return;
    const clear = event.key === "Backspace" || event.key === "Delete";
    if (!recording && !clear) return;
    event.preventDefault();
    event.stopPropagation();
    if (event.repeat || event.nativeEvent.isComposing) return;
    if (event.key === "Escape") return finish();
    if (clear) return finish("");
    if (["Control", "Alt", "Shift", "Meta", "AltGraph"].includes(event.key))
      return;
    const shortcut = recordHotkey(event.nativeEvent, platform);
    if (shortcut) finish(shortcut);
    else setInvalid(true);
  }

  return (
    <SettingRow
      label={label}
      htmlFor={id}
      hintId={id + "-hint"}
      hint={
        <span aria-live="polite">
          {invalid ? (
            <span className="text-danger-foreground">
              {t("host.preferences.invalidHotkey")}
            </span>
          ) : recording ? (
            t("settings.shortcutHelp")
          ) : (
            hint
          )}
        </span>
      }
    >
      <Button
        ref={button}
        id={id}
        type="button"
        size="sm"
        variant={recording ? "secondary" : "outline"}
        aria-pressed={recording}
        aria-invalid={invalid}
        aria-disabled={disabled}
        aria-label={label + " — " + display}
        aria-describedby={id + "-hint"}
        onClick={(event) => {
          if (disabled) return;
          if (recording) return finish();
          event.currentTarget.focus({ preventScroll: true });
          setRecording(true);
        }}
        onBlur={() => finish()}
        onKeyDown={keyDown}
      >
        {display}
      </Button>
      <Button
        type="button"
        size="sm"
        variant="ghost"
        disabled={disabled || !value}
        onClick={() => {
          button.current?.focus({ preventScroll: true });
          finish("");
        }}
      >
        {t("settings.shortcutClear")}
      </Button>
    </SettingRow>
  );
}
