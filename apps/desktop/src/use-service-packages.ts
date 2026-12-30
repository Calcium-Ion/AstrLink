import { useEffect, useRef, useState } from "react";
import {
  getServicePackages,
  updateServicePackage,
  updateServicePackageStrategy,
  type PackageStrategy,
  type ServicePackage,
  type ServicePackagePatch,
} from "./bridge";
import { isMixedPlanPackage, type UsageEntry } from "./service-package-model";
import type { Service } from "./service-model";
import { useWorkspaceSnapshot } from "./workspace-snapshots";

/**
 * Core's packages and their in-package strategy. The list is read again when
 * a package may gain or lose members: services added or removed, or a plan
 * read. Right after Core starts, accounts sit in a package with no plan until
 * Core reads their usage, so a newer read of such an account asks again.
 */
export function useServicePackages(
  ready: boolean,
  services: readonly Pick<Service, "id">[],
  usage: Record<string, UsageEntry | undefined>,
) {
  const [saved, cache] = useWorkspaceSnapshot<ServicePackage[] | null>(
    "service-packages",
    null,
  );
  const [packages, setPackages] = useState(saved);
  const packagesRef = useRef<ServicePackage[] | null>(packages);
  const savingRef = useRef<string | null>(null);
  const pendingReloadRef = useRef(false);
  const unplanned = new Set(
    (packages ?? [])
      .filter(
        (item) =>
          item.kind === "subscription" &&
          !item.plan_type &&
          !isMixedPlanPackage(item, usage),
      )
      .flatMap((item) => item.service_ids),
  );
  const membership = services
    .map((service) => {
      const read = usage[service.id]?.usage;
      return [
        service.id,
        read?.plan_type ?? "",
        unplanned.has(service.id) ? (read?.fetched_at ?? "") : "",
      ].join(":");
    })
    .sort()
    .join("\0");
  const [error, setError] = useState<string | null>(null);
  const [strategyError, setStrategyError] = useState<{
    id: string;
    message: string;
  } | null>(null);
  const [savingID, setSavingID] = useState<string | null>(null);
  const [revision, setRevision] = useState(0);
  const generation = useRef(0);
  useEffect(() => {
    const current = ++generation.current;
    if (!ready) return;
    if (savingRef.current !== null) {
      pendingReloadRef.current = true;
      return;
    }
    void getServicePackages()
      .then((value) => {
        if (current !== generation.current) return;
        packagesRef.current = value;
        setPackages(value);
        setError(null);
      })
      .catch((cause) => {
        if (current === generation.current) setError(String(cause));
      });
    return () => {
      generation.current++;
    };
  }, [ready, membership, revision]);
  useEffect(() => {
    if (packages) cache(packages);
  }, [packages, cache]);

  // Only strategy and preferred_service_id are taken from a save: membership
  // comes from the list, so one package's newer members cannot overlap another's.
  const applyOwn = (
    id: string,
    update: {
      strategy: PackageStrategy;
      preferred_service_id?: string;
    },
  ) => {
    const patchList = (current: ServicePackage[] | null) =>
      current?.map((item) => {
        if (item.id !== id) return item;
        const next: ServicePackage = { ...item, strategy: update.strategy };
        if (update.preferred_service_id) {
          next.preferred_service_id = update.preferred_service_id;
        } else {
          delete next.preferred_service_id;
        }
        return next;
      }) ?? null;
    packagesRef.current = patchList(packagesRef.current);
    setPackages((current) => {
      const next = patchList(current);
      packagesRef.current = next;
      return next;
    });
  };

  const setStrategy = async (id: string, strategy: PackageStrategy) => {
    if (savingRef.current !== null) return;
    const original = packagesRef.current?.find((item) => item.id === id);
    if (!original || original.strategy === strategy) return;
    savingRef.current = id;
    generation.current++;
    setSavingID(id);
    setStrategyError(null);
    applyOwn(id, {
      strategy,
      preferred_service_id: original.preferred_service_id,
    });
    try {
      const updated = await updateServicePackageStrategy(id, strategy);
      applyOwn(id, {
        strategy: updated.strategy,
        preferred_service_id: updated.preferred_service_id,
      });
    } catch (cause) {
      applyOwn(id, {
        strategy: original.strategy,
        preferred_service_id: original.preferred_service_id,
      });
      setStrategyError({ id, message: String(cause) });
      // The package may have been re-derived meanwhile, for example once its
      // plan was read; a fresh list shows the packages that exist now.
      pendingReloadRef.current = true;
    } finally {
      savingRef.current = null;
      setSavingID(null);
      if (pendingReloadRef.current) {
        pendingReloadRef.current = false;
        setRevision((value) => value + 1);
      }
    }
  };

  const setPreferred = async (
    packageId: string,
    serviceId: string | null,
    strategy?: PackageStrategy,
  ) => {
    if (savingRef.current !== null) return;
    const original = packagesRef.current?.find((item) => item.id === packageId);
    const normalizedPreferred = serviceId || undefined;
    const nextStrategy = strategy ?? original?.strategy;
    if (
      !original ||
      !nextStrategy ||
      (original.preferred_service_id === normalizedPreferred &&
        original.strategy === nextStrategy)
    )
      return;
    savingRef.current = packageId;
    generation.current++;
    setSavingID(packageId);
    setStrategyError(null);
    applyOwn(packageId, {
      strategy: nextStrategy,
      preferred_service_id: normalizedPreferred,
    });
    const patch: ServicePackagePatch = {
      preferred_service_id: serviceId === "" ? null : serviceId,
    };
    if (strategy !== undefined) {
      patch.strategy = strategy;
    }
    try {
      const updated = await updateServicePackage(packageId, patch);
      applyOwn(packageId, {
        strategy: updated.strategy,
        preferred_service_id: updated.preferred_service_id,
      });
    } catch (cause) {
      applyOwn(packageId, {
        strategy: original.strategy,
        preferred_service_id: original.preferred_service_id,
      });
      setStrategyError({ id: packageId, message: String(cause) });
      pendingReloadRef.current = true;
    } finally {
      savingRef.current = null;
      setSavingID(null);
      if (pendingReloadRef.current) {
        pendingReloadRef.current = false;
        setRevision((value) => value + 1);
      }
    }
  };

  return {
    packages,
    loading: ready && packages === null && error === null,
    error,
    strategyError,
    savingID,
    setStrategy,
    setPreferred,
    reload: () => {
      setError(null);
      setRevision((value) => value + 1);
    },
  };
}
