import { useRef, useState, type FormEvent } from "react";
import { pickRelayExecutable } from "./bridge";
import { useT } from "./i18n";
import type { RelayRoute, RelayAction } from "./acp-relay-model";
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
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { Switch } from "@/components/ui/switch";
import { Field } from "@/components/Field";
import { FormMessage } from "@/components/FormMessage";
import { HelpDisclosure } from "@/components/HelpDisclosure";
import { Plus, X } from "@/components/icons";

interface Variable {
  row: number;
  key: string;
  value: string;
  stored: boolean;
  touched: boolean;
}

export function ACPRouteDialog({
  route,
  onClose,
  onSave,
}: {
  route?: RelayRoute;
  onClose: () => void;
  onSave: (action: RelayAction) => Promise<void>;
}) {
  const t = useT();
  const [clientId, setClientId] = useState(route?.clientId);
  const [id, setID] = useState(route?.id ?? "");
  const [name, setName] = useState(route?.name ?? "");
  const [command, setCommand] = useState(route?.command ?? "");
  const [args, setArgs] = useState(route?.args ?? []);
  const [enabled, setEnabled] = useState(route?.enabled ?? true);
  const [variables, setVariables] = useState<Variable[]>(
    () =>
      route?.envKeys.map((key, row) => ({
        key,
        row,
        value: "",
        stored: true,
        touched: false,
      })) ?? [],
  );
  const rowNumber = useRef(variables.length);
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);
  async function browse() {
    try {
      const path = await pickRelayExecutable();
      if (path) {
        setCommand(path);
        setClientId(undefined);
      }
    } catch (cause) {
      setError(String(cause));
    }
  }
  function updateVariable(row: number, change: Partial<Variable>) {
    setVariables((values) =>
      values.map((item) => (item.row === row ? { ...item, ...change } : item)),
    );
  }
  async function save(event: FormEvent) {
    event.preventDefault();
    const env: Record<string, string | null> = Object.create(null);
    const keys = new Set<string>();
    for (const variable of variables) {
      if (
        !/^[A-Za-z_][A-Za-z0-9_]*$/.test(variable.key) ||
        keys.has(variable.key)
      ) {
        setError(t("acpRelay.invalidEnv"));
        return;
      }
      keys.add(variable.key);
      if (!variable.stored || variable.touched)
        env[variable.key] = variable.value;
    }
    for (const key of route?.envKeys ?? []) {
      if (!keys.has(key)) env[key] = null;
    }
    setError("");
    setSaving(true);
    try {
      await onSave({
        action: route ? "update" : "add",
        agent: id,
        revision: route?.revision,
        enabled,
        route: { clientId, id, name, command, args, env },
      });
      onClose();
    } catch (cause) {
      setError(String(cause));
    } finally {
      setSaving(false);
    }
  }
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !saving) onClose();
      }}
    >
      <DialogContent className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>
            {t(route ? "acpRelay.editRoute" : "acpRelay.customRoute")}
          </DialogTitle>
          <DialogDescription>
            {t(route?.managed ? "acpRelay.managedHint" : "acpRelay.routeHint")}
          </DialogDescription>
        </DialogHeader>
        <form
          onSubmit={(event) => void save(event)}
          className="grid min-w-0 gap-4"
        >
          <div className="grid gap-3 sm:grid-cols-2">
            <Field label={t("acpRelay.name")} htmlFor="route-name">
              <Input
                id="route-name"
                value={name}
                required
                maxLength={100}
                onChange={(e) => setName(e.target.value)}
              />
            </Field>
            <Field
              label={t("acpRelay.callName")}
              htmlFor="route-id"
              tooltip={t("acpRelay.idHint")}
              inDialog
            >
              <Input
                className="font-mono"
                id="route-id"
                value={id}
                required
                maxLength={64}
                pattern="[a-z0-9][a-z0-9_\-]{0,63}"
                title={t("acpRelay.idHint")}
                disabled={Boolean(route)}
                placeholder="code-review"
                onChange={(e) => setID(e.target.value)}
              />
            </Field>
          </div>
          {!route?.managed && (
            <>
              <Field
                label={t("acpRelay.command")}
                htmlFor="route-command"
                hint={t("acpRelay.commandHint")}
              >
                <div className="flex items-center gap-2">
                  <Input
                    className="min-w-0 flex-1 font-mono"
                    id="route-command"
                    value={command}
                    required
                    onChange={(e) => {
                      setCommand(e.target.value);
                      setClientId(undefined);
                    }}
                  />
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    onClick={() => void browse()}
                  >
                    {t("acpRelay.browse")}
                  </Button>
                </div>
              </Field>
              <Field
                label={t("acpRelay.args")}
                group
                tooltip={t("acpRelay.argsHint")}
                inDialog
              >
                {args.map((arg, index) => (
                  <div className="flex gap-2" key={index}>
                    <Textarea
                      className="min-h-8 flex-1 resize-y font-mono"
                      rows={1}
                      aria-label={t("acpRelay.argAt", { index: index + 1 })}
                      value={arg}
                      onChange={(e) =>
                        setArgs((values) =>
                          values.map((value, i) =>
                            i === index ? e.target.value : value,
                          ),
                        )
                      }
                    />
                    <Button
                      type="button"
                      size="icon-sm"
                      variant="ghost"
                      aria-label={t("acpRelay.dropArg", { index: index + 1 })}
                      onClick={() =>
                        setArgs((values) =>
                          values.filter((_, i) => i !== index),
                        )
                      }
                    >
                      <X />
                    </Button>
                  </div>
                ))}
                <Button
                  type="button"
                  className="w-fit"
                  size="sm"
                  variant="outline"
                  onClick={() => setArgs((values) => [...values, ""])}
                >
                  <Plus />
                  {t("acpRelay.addArg")}
                </Button>
              </Field>
              <HelpDisclosure
                title={t("acpRelay.env", { count: variables.length })}
              >
                {variables.map((v) => (
                  <div key={v.row} className="flex gap-2">
                    <Input
                      className="min-w-0 flex-1 font-mono"
                      aria-label={t("acpRelay.envKey")}
                      placeholder="NAME"
                      value={v.key}
                      disabled={v.stored}
                      onChange={(e) =>
                        updateVariable(v.row, { key: e.target.value })
                      }
                    />
                    <Input
                      className="min-w-0 flex-1"
                      aria-label={t("acpRelay.envValue")}
                      autoComplete="new-password"
                      type="password"
                      placeholder={t(
                        v.stored ? "acpRelay.savedValue" : "acpRelay.envValue",
                      )}
                      value={v.value}
                      onChange={(e) =>
                        updateVariable(v.row, {
                          value: e.target.value,
                          touched: true,
                        })
                      }
                    />
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-sm"
                      aria-label={t("acpRelay.dropEnv", { name: v.key })}
                      onClick={() =>
                        setVariables((values) =>
                          values.filter((item) => item.row !== v.row),
                        )
                      }
                    >
                      <X />
                    </Button>
                  </div>
                ))}
                <Button
                  className="w-fit"
                  variant="outline"
                  size="sm"
                  type="button"
                  onClick={() => {
                    const row = rowNumber.current++;
                    setVariables((values) => [
                      ...values,
                      {
                        row,
                        key: "",
                        value: "",
                        stored: false,
                        touched: false,
                      },
                    ]);
                  }}
                >
                  <Plus />
                  {t("acpRelay.addEnv")}
                </Button>
              </HelpDisclosure>
            </>
          )}
          <Label
            className="justify-between gap-3 border-t pt-3 text-sm leading-normal font-normal"
            htmlFor="route-enabled"
          >
            {t("acpRelay.publish")}
            <Switch
              id="route-enabled"
              checked={enabled}
              onCheckedChange={setEnabled}
            />
          </Label>
          {error && <FormMessage tone="error">{error}</FormMessage>}
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              disabled={saving}
              onClick={onClose}
            >
              {t("common.cancel")}
            </Button>
            <Button type="submit" disabled={saving}>
              {t("common.save")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
