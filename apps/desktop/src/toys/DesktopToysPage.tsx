// The desktop pets page: its own place in the sidebar, not a settings tab.
import { useEffect, useRef, useState } from "react";

import { FormMessage } from "@/components/FormMessage";
import { LoadingState } from "@/components/LoadingState";
import { ScrollWorkspace } from "@/components/ScrollWorkspace";
import { Button } from "@/components/ui/button";

import {
  getPetVisibility,
  getPreferences,
  listenPetVisibilityChanged,
  resumeDesktopPet,
  updateDesktopToys,
} from "../bridge";
import { formatMoment } from "../format-time";
import { i18n, useT } from "../i18n";
import type { PetVisibility } from "../native-host/bindings";
import { PageHeader } from "../PageHeader";
import { toysOn } from "../preferences-model";
import type {
  DesktopToysPreferences,
  SettingsSnapshot,
} from "../preferences-model";
import { getDesktopPlatform } from "../window-chrome";
import { useWorkspaceSnapshot } from "../workspace-snapshots";
import { DesktopToysSettings } from "./DesktopToysSettings";

/** The host says whether the pet can come out here: not on Wayland. */
export const hasDesktopToys = () =>
  getDesktopPlatform() !== "browser" &&
  window.__ASTRLINK_DESKTOP_TOYS__ === true;

const messageOf = (error: unknown) =>
  error instanceof Error ? error.message : i18n.t("settings.failed");

export function DesktopToysPage() {
  const t = useT();
  // The same cache the settings page reads, so neither shows stale values.
  const [settings, cacheSettings] =
    useWorkspaceSnapshot<SettingsSnapshot | null>(
      "preferences",
      null,
      "desktop",
    );
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const saves = useRef(0);
  const [visibility, setVisibility] = useState<PetVisibility | null>(null);
  const visibilityVersion = useRef(0);

  useEffect(() => {
    let active = true;
    const version = visibilityVersion.current;
    const failed = (reason: unknown) => {
      if (active) setError(messageOf(reason));
    };
    // Subscribe before reading so a right click while this page is open wins
    // over an older in-flight snapshot.
    const stop = listenPetVisibilityChanged((next) => {
      if (!active) return;
      visibilityVersion.current += 1;
      setVisibility(next);
    }).catch(failed);
    void getPetVisibility().then((next) => {
      if (active && version === visibilityVersion.current) setVisibility(next);
    }, failed);
    return () => {
      active = false;
      void stop.then((unlisten) => unlisten?.());
    };
  }, []);

  useEffect(() => {
    let cancelled = false;
    const version = saves.current;
    void getPreferences()
      .then((next) => {
        if (!cancelled && saves.current === version) cacheSettings(next);
      })
      .catch((reason: unknown) => {
        if (!cancelled) setError(messageOf(reason));
      });
    return () => {
      cancelled = true;
    };
  }, [cacheSettings]);

  const apply = async (next: DesktopToysPreferences) => {
    if (busy || !settings) return;
    const previous = settings;
    saves.current += 1;
    setBusy(true);
    setError(null);
    cacheSettings({
      ...settings,
      values: { ...settings.values, desktop_toys: next },
    });
    try {
      cacheSettings(await updateDesktopToys(next));
    } catch (reason) {
      cacheSettings(previous);
      setError(messageOf(reason));
    } finally {
      setBusy(false);
    }
  };

  const resume = async () => {
    if (busy) return;
    setBusy(true);
    setError(null);
    const version = ++visibilityVersion.current;
    try {
      const next = await resumeDesktopPet();
      if (version === visibilityVersion.current) setVisibility(next);
    } catch (reason) {
      setError(messageOf(reason));
    } finally {
      setBusy(false);
    }
  };

  const hidden =
    settings && toysOn(settings.values.desktop_toys).pet ? visibility : null;
  const timed = !!hidden?.hidden_until;
  return (
    <ScrollWorkspace
      className="gap-0"
      contentClassName="pb-2"
      contentSlot="desktop-toys-content"
      header={
        <PageHeader
          title={t("desktopToys.title")}
          variant="compact"
          className="min-h-12 flex-wrap"
          actions={
            hidden && (timed || hidden.fullscreen) ? (
              <>
                <span role="status" className="text-xs text-muted-foreground">
                  {timed
                    ? t(
                        hidden.fullscreen
                          ? "desktopToys.visibility.both"
                          : "desktopToys.visibility.until",
                        { time: formatMoment(hidden.hidden_until) },
                      )
                    : t("desktopToys.visibility.fullscreen")}
                </span>
                {timed ? (
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    disabled={busy}
                    onClick={() => void resume()}
                  >
                    {t(
                      hidden.fullscreen
                        ? "desktopToys.visibility.cancel"
                        : "desktopToys.visibility.show",
                    )}
                  </Button>
                ) : null}
              </>
            ) : null
          }
        />
      }
    >
      {error ? (
        <FormMessage className="mb-3 [overflow-wrap:anywhere]" tone="error">
          {error}
        </FormMessage>
      ) : null}
      {settings ? (
        <DesktopToysSettings
          disabled={busy}
          onChange={(next) => void apply(next)}
          value={settings.values.desktop_toys}
        />
      ) : error ? null : (
        <LoadingState label={t("settings.loading")} />
      )}
    </ScrollWorkspace>
  );
}
