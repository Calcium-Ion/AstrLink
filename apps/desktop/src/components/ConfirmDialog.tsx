import { useRef, type ReactNode } from "react";

import { i18n } from "@/i18n";
import { useExitSnapshot } from "@/lib/exit-snapshot";

import { BadgeAlert } from "@/components/icons";
import { LoadingState } from "@/components/LoadingState";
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
  /** A second explicit decision when dismissing must leave the request pending. */
  secondaryAction?: ReactNode;
  /** Replace the confirm action while waiting for another participant. */
  pendingLabel?: string;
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

export function ConfirmDialog(props: ConfirmDialogProps) {
  const { onCancel, onConfirm, open } = props;
  // Callers close the dialog by clearing the state that picks its copy, so the
  // exit animation keeps what was being confirmed instead of another prompt.
  const {
    cancelLabel = i18n.t("common.cancel"),
    secondaryAction,
    pendingLabel,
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
            ? "top-[calc(50%+var(--window-chrome-height)/2)] max-h-[calc(100dvh-2rem-var(--window-chrome-height))] grid-rows-[minmax(0,1fr)_auto] overflow-hidden gap-3 data-[size=default]:sm:max-w-xl"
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
          {secondaryAction}
          {pendingLabel ? (
            <LoadingState label={pendingLabel} className="text-xs" />
          ) : (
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
          )}
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
