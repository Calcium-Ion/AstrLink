import { ChoiceCard } from "@/components/ChoiceCard";
import { SettingSwitchRow } from "@/components/SettingRow";
import { Badge } from "@/components/ui/badge";
import { Checkbox } from "@/components/ui/checkbox";
import { Label } from "@/components/ui/label";
import { RadioGroup } from "@/components/ui/radio-group";
import { cn } from "@/lib/utils";
import { useT } from "./i18n";
import {
  connectRoles,
  effectiveSyncScope,
  requiresServices,
  scopeKeys,
  type ConnectRole,
  type SyncScope,
} from "./connect-model";

export function RoleCards({
  role,
  disabled,
  onChange,
}: {
  role: ConnectRole;
  disabled?: boolean;
  onChange: (role: ConnectRole) => void;
}) {
  const t = useT();
  return (
    <RadioGroup
      aria-label={t("connect.pair.role")}
      className="grid-cols-1 gap-2 sm:grid-cols-3"
      disabled={disabled}
      value={role}
      onValueChange={(value) => {
        const next = connectRoles.find((option) => option === value);
        if (next) onChange(next);
      }}
    >
      {connectRoles.map((option) => (
        <ChoiceCard
          key={option}
          value={option}
          selected={role === option}
          disabled={disabled}
          label={t(`connect.role.${option}`)}
          description={t(`connect.role.${option}Hint`)}
          className={cn(
            "gap-1.5 p-2 [&_[role=radio]]:mt-0.5 [&_[role=radio]]:border-muted-foreground [&_strong]:leading-5",
            role === option &&
              "border-primary text-accent-foreground ring-1 ring-primary hover:border-primary [&_[role=radio]]:border-primary [&_small]:text-accent-foreground",
          )}
        />
      ))}
    </RadioGroup>
  );
}

export function ScopeFields({
  scope,
  disabled,
  invite,
  onChange,
}: {
  scope: SyncScope;
  disabled?: boolean;
  invite?: boolean;
  onChange: (scope: SyncScope) => void;
}) {
  const t = useT();
  const effective = effectiveSyncScope(scope);
  return (
    <div className={invite ? "flex flex-wrap gap-3" : undefined}>
      {scopeKeys.map((key) => {
        const locked = !effective.services && requiresServices(key);
        const hint = locked
          ? t("connect.needsServices")
          : !invite && key === "credentials"
            ? t("connect.credentialsOauthHint")
            : undefined;
        const label = t(`settings.sync.scope.${key}`);
        const change = (checked: boolean) =>
          onChange(effectiveSyncScope({ ...effective, [key]: checked }));
        if (invite)
          return (
            <Label
              key={key}
              title={hint}
              className={cn("gap-1.5", locked && "opacity-60")}
            >
              <Checkbox
                aria-label={label}
                checked={effective[key]}
                disabled={disabled || locked}
                onCheckedChange={(checked) => change(checked === true)}
              />
              {label}
            </Label>
          );
        return (
          <SettingSwitchRow
            key={key}
            checked={effective[key]}
            disabled={disabled || locked}
            hint={hint}
            label={
              <>
                {label}
                {(key === "credentials" || key === "tokens") && (
                  <Badge variant="accent" className="ml-2">
                    {t("connect.sensitive")}
                  </Badge>
                )}
              </>
            }
            onCheckedChange={change}
          />
        );
      })}
      {invite && !effective.services && (
        <p className="basis-full text-xs text-muted-foreground">
          {t("connect.needsServices")}
        </p>
      )}
    </div>
  );
}
