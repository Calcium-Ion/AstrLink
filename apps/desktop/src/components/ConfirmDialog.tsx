import { useEffect, useId, useRef, type ReactNode } from "react";
import { getAppBranding } from "@/app-branding";
import { PanelBody, PanelFooter, PanelHeader } from "@/components/Panel";
import { Button } from "@/components/ui/button";
import { isImeKeyEvent } from "@/lib/ime";

import { i18n } from "@/i18n";
import { useExitSnapshot } from "@/lib/exit-snapshot";

import { BadgeAlert } from "@/components/icons";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";

/** `warning` puts a warning icon on the title, for a risk the user accepts. */
type ConfirmDialogTone = "default" | "warning";

interface ConfirmDialogProps {
  cancelLabel?: string;
  confirmLabel: string;
  confirmDisabled?: boolean;
  description: ReactNode;
  destructive?: boolean;
  disabled?: boolean;
  onCancel: () => void;
  onConfirm: () => void;
  open: boolean;
  title: string;
  tone?: ConfirmDialogTone;
  /** Room for a table, such as values before and after a change. */
  wide?: boolean;
  /** Pin title and actions while a long form or list scrolls. */
  scrollBody?: boolean;
}

/** A confirmation that owns its OS window. Keep the title bar accessible,
 * scroll just the body, and never turn incidental typing into consent. */
export function ConfirmWindow({
  title,
  description,
  cancelLabel = i18n.t("common.cancel"),
  confirmLabel,
  disabled,
  confirmDisabled,
  onCancel,
  onConfirm,
}: Omit<
  ConfirmDialogProps,
  "open" | "wide" | "scrollBody" | "tone" | "destructive"
>) {
  const heading = useId();
  const brand = getAppBranding();
  useEffect(() => {
    const escape = (event: KeyboardEvent) => {
      if (
        disabled ||
        event.key !== "Escape" ||
        event.repeat ||
        event.defaultPrevented ||
        isImeKeyEvent(event)
      )
        return;
      event.preventDefault();
      onCancel();
    };
    window.addEventListener("keydown", escape);
    return () => window.removeEventListener("keydown", escape);
  }, [disabled, onCancel]);
  return (
    <main
      role="alertdialog"
      aria-labelledby={heading}
      className="flex h-dvh min-h-0 flex-col overflow-hidden bg-card pt-[var(--window-chrome-height)] text-card-foreground"
    >
      <PanelHeader
        size="sm"
        icon={<img alt="" className="size-6" src={brand.logo} />}
        actions={
          <span className="text-xs font-medium text-muted-foreground">
            {brand.name}
          </span>
        }
      >
        <h1 id={heading} className="text-sm font-semibold">
          {title}
        </h1>
      </PanelHeader>
      <PanelBody className="py-3 text-xs leading-relaxed text-text-secondary">
        {description}
      </PanelBody>
      <PanelFooter
        actions={
          <>
            <Button
              type="button"
              variant="outline"
              disabled={disabled}
              onClick={onCancel}
            >
              {cancelLabel}
            </Button>
            <Button
              type="button"
              disabled={disabled || confirmDisabled}
              onClick={onConfirm}
            >
              {confirmLabel}
            </Button>
          </>
        }
      />
    </main>
  );
}

export function ConfirmDialog(props: ConfirmDialogProps) {
  const { onCancel, onConfirm, open } = props;
  // Callers close the dialog by clearing the state that picks its copy, so the
  // exit animation keeps what was being confirmed instead of another prompt.
  const {
    cancelLabel = i18n.t("common.cancel"),
    confirmLabel,
    confirmDisabled = false,
    description,
    destructive = false,
    disabled = false,
    title,
    tone = "default",
    wide = false,
    scrollBody = false,
  } = useExitSnapshot(props, open);
  const actionPendingRef = useRef(false);
  return (
    <AlertDialog
      open={open}
      onOpenChange={(nextOpen) => {
        if (nextOpen) return;
        if (actionPendingRef.current) {
          actionPendingRef.current = false;
          return;
        }
        onCancel();
      }}
    >
      <AlertDialogContent
        className={
          scrollBody
            ? "grid-rows-[minmax(0,1fr)_auto] overflow-hidden gap-3 data-[size=default]:sm:max-w-xl"
            : wide
              ? "data-[size=default]:sm:max-w-3xl"
              : undefined
        }
      >
        <AlertDialogHeader
          className={
            scrollBody
              ? "min-h-0 grid-rows-[auto_minmax(0,1fr)] items-stretch justify-items-stretch text-left sm:group-data-[size=default]/alert-dialog-content:place-items-stretch"
              : undefined
          }
        >
          <AlertDialogTitle
            className={
              tone === "warning" ? "flex items-center gap-2" : undefined
            }
          >
            {tone === "warning" ? (
              <BadgeAlert aria-hidden="true" className="size-5 text-warning" />
            ) : null}
            {title}
          </AlertDialogTitle>
          <AlertDialogDescription asChild>
            <div
              className={
                scrollBody
                  ? "min-h-0 w-full overflow-y-auto overscroll-contain p-0.5 text-left"
                  : wide
                    ? "w-full space-y-2"
                    : "space-y-2"
              }
            >
              {description}
            </div>
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel disabled={disabled}>
            {cancelLabel}
          </AlertDialogCancel>
          <AlertDialogAction
            disabled={disabled || confirmDisabled}
            onClick={() => {
              // onConfirm reads the caller's already-cleared state while closing.
              if (!open) return;
              actionPendingRef.current = true;
              onConfirm();
            }}
            variant={destructive ? "destructive" : "default"}
          >
            {confirmLabel}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
