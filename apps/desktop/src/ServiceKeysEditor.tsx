import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type ClipboardEvent as ReactClipboardEvent,
} from "react";

import { EmptyState } from "@/components/EmptyState";
import { IconButton } from "@/components/IconButton";
import { Panel } from "@/components/Panel";
import { SegmentedControl } from "@/components/SegmentedControl";
import { StatusBadge } from "@/components/StatusBadge";
import {
  ArrowDown,
  ArrowUp,
  Flask,
  Key,
  Plus,
  RotateCcw,
  X,
} from "@/components/icons";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { Textarea } from "@/components/ui/textarea";
import { cn } from "@/lib/utils";

import { useT } from "./i18n";
import { notify } from "./notify";
import {
  createDraftKeyClientID,
  formatCooldownRemaining,
  isMultiLineKeyPaste,
  KEY_ROTATION_STRATEGIES,
  keyCooldownRemainingSeconds,
  keyDisplayLabel,
  keyHealthStatus,
  MAX_SERVICE_KEY_LABEL_LENGTH,
  MAX_SERVICE_KEYS,
  parseBatchKeysInput,
  serviceKeyRiskLabel,
  summarizeKeyPool,
  type DraftServiceKey,
} from "./service-key-pool-model";
import type { KeyRotationStrategy, ServiceKey } from "./service-model";
import { useCooldownClock } from "./use-cooldown-clock";

export interface ServiceKeysEditorProps {
  className?: string;
  keys: readonly DraftServiceKey[];
  strategy: KeyRotationStrategy;
  disabled?: boolean;
  now?: Date;
  /** Increment to focus the last unsaved secret input (e.g. after "+ Add Key"). */
  focusLatestToken?: number;
  /** Opens the test dialog pre-selected to a saved key. */
  onTestKey?: (keyId: string) => void;
  /** Immediately clears persisted risk and live cooldown on a saved key. */
  onClearKeyRisk?: (keyId: string) => void;
  /** Currently busy key ID (e.g. clear risk in flight). */
  clearingKeyId?: string | null;
  /** Switches back to single-key input mode when allowed. */
  onExitPool?: () => void;
  onChange: (keys: DraftServiceKey[]) => void;
  onStrategyChange: (strategy: KeyRotationStrategy) => void;
}

export function ServiceKeysEditor({
  className,
  keys,
  strategy,
  disabled = false,
  now,
  focusLatestToken = 0,
  onTestKey,
  onClearKeyRisk,
  clearingKeyId = null,
  onExitPool,
  onChange,
  onStrategyChange,
}: ServiceKeysEditorProps) {
  const t = useT();
  const cooldownUntils = useMemo(
    () => keys.map((item) => (item.clearRisk ? undefined : item.cooldownUntil)),
    [keys],
  );
  const effectiveNow = useCooldownClock(cooldownUntils, now);
  const [rotatingKeys, setRotatingKeys] = useState<ReadonlySet<string>>(
    () => new Set(),
  );
  const [batchOpen, setBatchOpen] = useState(false);
  const [batchText, setBatchText] = useState("");
  const [pendingFocusKey, setPendingFocusKey] = useState<string | null>(null);
  const handledFocusToken = useRef(0);
  const secretInputRefs = useRef<Record<string, HTMLInputElement | null>>({});

  useEffect(() => {
    if (!pendingFocusKey) return;
    const node = secretInputRefs.current[pendingFocusKey];
    if (node) {
      node.focus({ preventScroll: true });
      setPendingFocusKey(null);
    }
  }, [keys, pendingFocusKey]);

  useEffect(() => {
    if (focusLatestToken <= 0) {
      handledFocusToken.current = 0;
      return;
    }
    if (focusLatestToken === handledFocusToken.current) return;
    handledFocusToken.current = focusLatestToken;
    for (let index = keys.length - 1; index >= 0; index -= 1) {
      const candidate = keys[index];
      if (!candidate.id && !candidate.keepSingleCredential) {
        setPendingFocusKey(candidate.clientKey);
        return;
      }
    }
  }, [focusLatestToken, keys]);

  const savedKeysForSummary = useMemo<ServiceKey[]>(
    () =>
      keys
        .filter((item): item is DraftServiceKey & { id: string } =>
          Boolean(item.id),
        )
        .map((item) => ({
          id: item.id,
          label: item.label || undefined,
          enabled: item.enabled,
          cooldown_until: item.clearRisk ? undefined : item.cooldownUntil,
          risk: item.clearRisk ? undefined : item.risk,
        })),
    [keys],
  );

  const summary = useMemo(
    () => summarizeKeyPool(savedKeysForSummary, effectiveNow),
    [effectiveNow, savedKeysForSummary],
  );

  const remainingCapacity = Math.max(0, MAX_SERVICE_KEYS - keys.length);
  const existingTypedSecrets = useMemo(
    () => keys.map((item) => item.secret.trim()).filter(Boolean),
    [keys],
  );

  const batchPreview = useMemo(
    () =>
      parseBatchKeysInput(batchText, existingTypedSecrets, remainingCapacity),
    [batchText, existingTypedSecrets, remainingCapacity],
  );

  const updateKey = (
    clientKey: string,
    patch: Partial<DraftServiceKey>,
  ): void => {
    onChange(
      keys.map((item) =>
        item.clientKey === clientKey ? { ...item, ...patch } : item,
      ),
    );
  };

  const moveKey = (index: number, delta: -1 | 1): void => {
    const target = index + delta;
    if (target < 0 || target >= keys.length) return;
    const next = [...keys];
    const [moved] = next.splice(index, 1);
    next.splice(target, 0, moved);
    onChange(next);
  };

  const removeKey = (clientKey: string): void => {
    setRotatingKeys((current) => {
      if (!current.has(clientKey)) return current;
      const next = new Set(current);
      next.delete(clientKey);
      return next;
    });
    onChange(keys.filter((item) => item.clientKey !== clientKey));
  };

  const addEmptyKey = (): void => {
    if (keys.length >= MAX_SERVICE_KEYS) return;
    const clientKey = createDraftKeyClientID();
    onChange([
      ...keys,
      {
        clientKey,
        label: "",
        enabled: true,
        secret: "",
      },
    ]);
    setPendingFocusKey(clientKey);
  };

  const startRotating = (clientKey: string): void => {
    setRotatingKeys((current) => {
      const next = new Set(current);
      next.add(clientKey);
      return next;
    });
    setPendingFocusKey(clientKey);
  };

  const cancelRotating = (clientKey: string): void => {
    setRotatingKeys((current) => {
      if (!current.has(clientKey)) return current;
      const next = new Set(current);
      next.delete(clientKey);
      return next;
    });
    updateKey(clientKey, { secret: "" });
  };

  const handleRowSecretPaste = (
    event: ReactClipboardEvent<HTMLInputElement>,
    row: DraftServiceKey,
  ): void => {
    const pasted = event.clipboardData?.getData("text") ?? "";
    if (!isMultiLineKeyPaste(pasted)) return;
    event.preventDefault();
    const otherSecrets = keys
      .filter((item) => item.clientKey !== row.clientKey)
      .map((item) => item.secret.trim())
      .filter(Boolean);
    const parsed = parseBatchKeysInput(
      pasted,
      otherSecrets,
      MAX_SERVICE_KEYS - keys.length + 1,
    );
    if (parsed.secrets.length === 0) {
      notify.warning(t("services.keyPool.batchNoneValidToast"));
      return;
    }
    const [first, ...rest] = parsed.secrets;
    const next: DraftServiceKey[] = [];
    for (const item of keys) {
      if (item.clientKey === row.clientKey) {
        next.push({
          ...item,
          secret: first,
          keepSingleCredential: false,
        });
        for (const extra of rest) {
          next.push({
            clientKey: createDraftKeyClientID(),
            label: "",
            enabled: true,
            secret: extra,
          });
        }
      } else {
        next.push(item);
      }
    }
    onChange(next);
    const skipped = parsed.duplicateCount + parsed.truncatedCount;
    notify.success(
      skipped > 0
        ? t("services.keyPool.batchImportedWithSkipsToast", {
            count: parsed.secrets.length,
            skipped,
          })
        : t("services.keyPool.batchImportedToast", {
            count: parsed.secrets.length,
          }),
    );
  };

  const commitBatchImport = (): void => {
    if (batchPreview.secrets.length === 0) return;
    const additions: DraftServiceKey[] = batchPreview.secrets.map((secret) => ({
      clientKey: createDraftKeyClientID(),
      label: "",
      enabled: true,
      secret,
    }));
    onChange([...keys, ...additions]);
    const skipped = batchPreview.duplicateCount + batchPreview.truncatedCount;
    notify.success(
      skipped > 0
        ? t("services.keyPool.batchImportedWithSkipsToast", {
            count: additions.length,
            skipped,
          })
        : t("services.keyPool.batchImportedToast", {
            count: additions.length,
          }),
    );
    setBatchText("");
    setBatchOpen(false);
  };

  const atLimit = keys.length >= MAX_SERVICE_KEYS;

  return (
    <Panel className={cn("min-w-0", className)} data-testid="service-keys-pool">
      <div className="flex min-w-0 flex-wrap items-center justify-between gap-2 border-b px-4 py-2.5">
        <div className="flex min-w-0 items-center gap-2">
          <Key aria-hidden="true" className="size-4 shrink-0 text-primary" />
          <h3 className="text-sm font-semibold">
            {t("services.keyPool.title")}
          </h3>
          <Badge
            className="tabular-nums"
            data-testid="service-keys-summary-badge"
            variant="secondary"
          >
            {savedKeysForSummary.length > 0 &&
            savedKeysForSummary.length === keys.length
              ? t("services.keyPool.availableSummary", {
                  available: summary.available,
                  total: summary.total,
                })
              : t("services.keyPool.keyCount", { count: keys.length })}
          </Badge>
        </div>
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <SegmentedControl<KeyRotationStrategy>
            disabled={disabled}
            label={t("services.keyPool.strategyLabel")}
            onValueChange={onStrategyChange}
            options={KEY_ROTATION_STRATEGIES.map((value) => ({
              value,
              label: t(`services.keyPool.strategies.${value}`),
            }))}
            value={strategy}
          />
          <Button
            data-testid="keys-batch-paste"
            disabled={disabled || atLimit}
            onClick={() => setBatchOpen(true)}
            size="sm"
            type="button"
            variant="outline"
          >
            {t("services.keyPool.batchPaste")}
          </Button>
          <Button
            data-testid="keys-add-row"
            disabled={disabled || atLimit}
            onClick={addEmptyKey}
            size="sm"
            type="button"
          >
            <Plus aria-hidden="true" />
            {t("services.keyPool.addKey")}
          </Button>
          {onExitPool ? (
            <Button
              data-testid="keys-exit-pool"
              disabled={disabled}
              onClick={onExitPool}
              size="sm"
              type="button"
              variant="ghost"
            >
              {t("services.keyPool.exitMode")}
            </Button>
          ) : null}
        </div>
      </div>

      {keys.length === 0 ? (
        <EmptyState
          className="border-0 py-6"
          description={t("services.keyPool.emptyHint")}
          title={t("services.keyPool.emptyTitle")}
        />
      ) : (
        <Table
          aria-label={t("services.keyPool.title")}
          containerClassName="max-h-80 overflow-y-auto overscroll-contain"
        >
          <TableHeader className="sticky top-0 z-10 bg-card">
            <TableRow>
              <TableHead className="w-16">
                {t("services.keyPool.columnOrder")}
              </TableHead>
              <TableHead className="min-w-28">
                {t("services.keyPool.columnLabel")}
              </TableHead>
              <TableHead className="min-w-48">
                {t("services.keyPool.columnSecret")}
              </TableHead>
              <TableHead className="w-36">
                {t("services.keyPool.columnStatus")}
              </TableHead>
              <TableHead className="w-16">
                {t("services.keyPool.columnEnabled")}
              </TableHead>
              <TableHead className="w-28 text-right">
                {t("services.keyPool.columnActions")}
              </TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {keys.map((row, index) => {
              const displayName = keyDisplayLabel(row, index);
              const isSaved = Boolean(row.id);
              const isPromoted = Boolean(!isSaved && row.keepSingleCredential);
              const isRotating = rotatingKeys.has(row.clientKey);
              const cooldownSec = row.clearRisk
                ? 0
                : keyCooldownRemainingSeconds(
                    { cooldown_until: row.cooldownUntil },
                    effectiveNow,
                  );
              const status = isSaved
                ? keyHealthStatus(
                    {
                      enabled: row.enabled,
                      cooldown_until: row.clearRisk
                        ? undefined
                        : row.cooldownUntil,
                      risk: row.clearRisk ? undefined : row.risk,
                    },
                    effectiveNow,
                  )
                : null;
              const hasActiveIssue =
                isSaved &&
                !row.clearRisk &&
                (row.risk?.state === "suspended" || cooldownSec > 0);
              const isClearing = Boolean(row.id && clearingKeyId === row.id);

              return (
                <TableRow
                  data-key-id={row.id ?? undefined}
                  data-testid="editor-key-row"
                  key={row.clientKey}
                >
                  <TableCell>
                    <div className="flex items-center gap-0.5">
                      <IconButton
                        data-testid="editor-key-move-up"
                        disabled={disabled || index === 0}
                        label={t("services.keyPool.moveUp", {
                          name: displayName,
                        })}
                        onClick={() => moveKey(index, -1)}
                        size="icon-xs"
                        type="button"
                      >
                        <ArrowUp aria-hidden="true" />
                      </IconButton>
                      <IconButton
                        data-testid="editor-key-move-down"
                        disabled={disabled || index === keys.length - 1}
                        label={t("services.keyPool.moveDown", {
                          name: displayName,
                        })}
                        onClick={() => moveKey(index, 1)}
                        size="icon-xs"
                        type="button"
                      >
                        <ArrowDown aria-hidden="true" />
                      </IconButton>
                    </div>
                  </TableCell>
                  <TableCell>
                    <Input
                      aria-label={t("services.keyPool.labelAria", {
                        name: displayName,
                      })}
                      className="h-7 text-xs"
                      data-testid="editor-key-label"
                      disabled={disabled}
                      maxLength={MAX_SERVICE_KEY_LABEL_LENGTH}
                      onChange={(event) =>
                        updateKey(row.clientKey, { label: event.target.value })
                      }
                      placeholder={t("services.keyPool.labelPlaceholder")}
                      value={row.label}
                    />
                  </TableCell>
                  <TableCell>
                    {isSaved && !isRotating ? (
                      <div className="flex min-w-0 items-center gap-1.5">
                        {row.credentialHint ? (
                          <code
                            className="truncate rounded-sm bg-muted px-1.5 py-0.5 font-mono text-xs text-muted-foreground"
                            data-testid="editor-key-hint"
                          >
                            {row.credentialHint}
                          </code>
                        ) : (
                          <Badge variant="secondary">
                            {t("services.keyPool.savedBadge")}
                          </Badge>
                        )}
                        <Button
                          className="h-6 px-2 text-xs"
                          data-testid="editor-key-rotate"
                          disabled={disabled}
                          onClick={() => startRotating(row.clientKey)}
                          size="xs"
                          type="button"
                          variant="ghost"
                        >
                          {t("services.keyPool.replaceSecret")}
                        </Button>
                      </div>
                    ) : isPromoted && !isRotating ? (
                      <div className="flex min-w-0 items-center gap-1.5">
                        <Badge
                          data-testid="editor-key-promoted"
                          variant="secondary"
                        >
                          {row.credentialHint
                            ? t("services.keyPool.promotedLegacyHint", {
                                hint: row.credentialHint,
                              })
                            : t("services.keyPool.promotedLegacy")}
                        </Badge>
                        <Button
                          className="h-6 px-2 text-xs"
                          data-testid="editor-key-rotate"
                          disabled={disabled}
                          onClick={() => startRotating(row.clientKey)}
                          size="xs"
                          type="button"
                          variant="ghost"
                        >
                          {t("services.keyPool.replaceSecret")}
                        </Button>
                      </div>
                    ) : (
                      <div className="flex min-w-0 items-center gap-1">
                        <Input
                          aria-label={t("services.keyPool.secretAria", {
                            name: displayName,
                          })}
                          autoComplete="new-password"
                          className="h-7 min-w-0 flex-1 text-xs"
                          data-testid="editor-key-secret"
                          disabled={disabled}
                          maxLength={16_384}
                          onChange={(event) =>
                            updateKey(row.clientKey, {
                              secret: event.target.value,
                            })
                          }
                          onPaste={(event) => handleRowSecretPaste(event, row)}
                          placeholder={
                            isSaved || isPromoted
                              ? t("services.keyPool.newSecretPlaceholder")
                              : t("services.apiKeyPaste")
                          }
                          ref={(node) => {
                            secretInputRefs.current[row.clientKey] = node;
                          }}
                          type="password"
                          value={row.secret}
                        />
                        {isSaved || isPromoted ? (
                          <Button
                            className="h-6 shrink-0 px-2 text-xs"
                            data-testid="editor-key-cancel-rotate"
                            disabled={disabled}
                            onClick={() => cancelRotating(row.clientKey)}
                            size="xs"
                            type="button"
                            variant="ghost"
                          >
                            {t("common.cancel")}
                          </Button>
                        ) : null}
                      </div>
                    )}
                  </TableCell>
                  <TableCell>
                    {!isSaved ? (
                      <StatusBadge tone="neutral">
                        {t("services.keyPool.statusPendingSave")}
                      </StatusBadge>
                    ) : row.clearRisk ? (
                      <StatusBadge tone="positive">
                        {t("services.keyPool.statusWillRestore")}
                      </StatusBadge>
                    ) : status === "active" ? (
                      <StatusBadge tone="positive">
                        {t("services.keyPool.statusActive")}
                      </StatusBadge>
                    ) : status === "cooling" ? (
                      <StatusBadge tone="pending">
                        {t("services.keyPool.statusCooling", {
                          time: formatCooldownRemaining(cooldownSec),
                        })}
                      </StatusBadge>
                    ) : status === "suspended" ? (
                      <StatusBadge title={row.risk?.message} tone="negative">
                        {serviceKeyRiskLabel(row.risk?.code)}
                      </StatusBadge>
                    ) : (
                      <StatusBadge tone="neutral">
                        {t("common.disabled")}
                      </StatusBadge>
                    )}
                  </TableCell>
                  <TableCell>
                    <Switch
                      aria-label={t("services.keyPool.toggleKeyAria", {
                        name: displayName,
                      })}
                      checked={row.enabled}
                      data-testid="editor-key-enabled"
                      disabled={disabled}
                      onCheckedChange={(checked) =>
                        updateKey(row.clientKey, { enabled: checked })
                      }
                      size="sm"
                    />
                  </TableCell>
                  <TableCell className="text-right">
                    <div className="flex items-center justify-end gap-0.5">
                      {isSaved && onTestKey ? (
                        <IconButton
                          data-testid="editor-key-test"
                          disabled={disabled}
                          label={t("services.keyPool.testKeyAria", {
                            name: displayName,
                          })}
                          onClick={() => onTestKey(row.id!)}
                          size="icon-xs"
                          type="button"
                        >
                          <Flask aria-hidden="true" />
                        </IconButton>
                      ) : null}
                      {hasActiveIssue ? (
                        <IconButton
                          data-testid="editor-key-clear-risk"
                          disabled={disabled || isClearing}
                          label={t("services.keyPool.clearRiskAria", {
                            name: displayName,
                          })}
                          onClick={() => {
                            if (onClearKeyRisk && row.id) {
                              onClearKeyRisk(row.id);
                            } else {
                              updateKey(row.clientKey, { clearRisk: true });
                            }
                          }}
                          size="icon-xs"
                          type="button"
                        >
                          <RotateCcw aria-hidden="true" />
                        </IconButton>
                      ) : null}
                      <IconButton
                        data-testid="editor-key-remove"
                        disabled={disabled}
                        label={t("services.keyPool.removeKeyAria", {
                          name: displayName,
                        })}
                        onClick={() => removeKey(row.clientKey)}
                        size="icon-xs"
                        type="button"
                      >
                        <X aria-hidden="true" />
                      </IconButton>
                    </div>
                  </TableCell>
                </TableRow>
              );
            })}
          </TableBody>
        </Table>
      )}

      {atLimit ? (
        <p className="border-t px-4 py-2 text-xs text-muted-foreground">
          {t("services.keyPool.limitReached", { max: MAX_SERVICE_KEYS })}
        </p>
      ) : null}

      <Dialog
        onOpenChange={(open) => {
          setBatchOpen(open);
          if (!open) setBatchText("");
        }}
        open={batchOpen}
      >
        <DialogContent data-testid="batch-keys-dialog">
          <DialogHeader>
            <DialogTitle>{t("services.keyPool.batchDialogTitle")}</DialogTitle>
            <DialogDescription>
              {t("services.keyPool.batchDialogDescription")}
            </DialogDescription>
          </DialogHeader>
          <div className="grid gap-3">
            <Textarea
              aria-label={t("services.keyPool.batchTextareaAria")}
              className="min-h-40 font-mono text-xs"
              data-testid="batch-keys-textarea"
              onChange={(event) => setBatchText(event.target.value)}
              placeholder={t("services.keyPool.batchPlaceholder")}
              rows={8}
              value={batchText}
            />
            <div
              className="flex flex-wrap items-center gap-2"
              data-testid="batch-keys-preview"
            >
              <Badge
                variant={
                  batchPreview.secrets.length > 0 ? "accent" : "secondary"
                }
              >
                {t("services.keyPool.batchPreviewValid", {
                  count: batchPreview.secrets.length,
                })}
              </Badge>
              {batchPreview.duplicateCount > 0 ? (
                <Badge variant="secondary">
                  {t("services.keyPool.batchPreviewDuplicate", {
                    count: batchPreview.duplicateCount,
                  })}
                </Badge>
              ) : null}
              {batchPreview.truncatedCount > 0 ? (
                <Badge variant="destructive">
                  {t("services.keyPool.batchPreviewTruncated", {
                    count: batchPreview.truncatedCount,
                    max: MAX_SERVICE_KEYS,
                  })}
                </Badge>
              ) : null}
            </div>
          </div>
          <DialogFooter>
            <Button
              onClick={() => {
                setBatchOpen(false);
                setBatchText("");
              }}
              type="button"
              variant="outline"
            >
              {t("common.cancel")}
            </Button>
            <Button
              data-testid="batch-keys-confirm"
              disabled={batchPreview.secrets.length === 0}
              onClick={commitBatchImport}
              type="button"
            >
              {t("services.keyPool.batchImportAction", {
                count: batchPreview.secrets.length,
              })}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </Panel>
  );
}
