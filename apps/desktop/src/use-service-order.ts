import { useWorkspaceSnapshot } from "./workspace-snapshots";
import { useEffect, useRef, useState } from "react";
import {
  getServiceOrder,
  updateServiceOrder,
  type ServiceOrderRecord,
} from "./bridge";
import type { Service } from "./service-model";

export function useServiceOrder<T extends Pick<Service, "id"> = Service>(
  services: readonly T[],
  ready: boolean,
  onRefresh: () => void | Promise<void>,
) {
  const [savedRecord, cacheRecord] =
    useWorkspaceSnapshot<ServiceOrderRecord | null>("service-order", null);
  const [record, setRecord] = useState(savedRecord);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [revision, setRevision] = useState(0);
  const [loaded, setLoaded] = useState(false);
  const locked = useRef(false);
  const generation = useRef(0);
  const identities = services
    .map((service) => service.id)
    .sort()
    .join("\0");
  useEffect(() => {
    const current = ++generation.current;
    setLoaded(false);
    setRecord(savedRecord);
    if (!ready) return;
    void getServiceOrder()
      .then((value) => {
        if (current === generation.current) {
          cacheRecord(value);
          setRecord(value);
          setLoaded(true);
        }
      })
      .catch((cause) => {
        if (current === generation.current) setError(String(cause));
      });
    return () => {
      generation.current++;
    };
  }, [ready, identities, revision, cacheRecord]);
  const positions = new Map(
    record?.service_ids.map((id, index) => [id, index]),
  );
  const ordered = [...services].sort(
    (a, b) =>
      (positions.get(a.id) ?? Infinity) - (positions.get(b.id) ?? Infinity) ||
      a.id.localeCompare(b.id),
  );
  const complete =
    loaded &&
    record !== null &&
    record.service_ids.length === services.length &&
    services.every((service) => positions.has(service.id));
  const save = async (items: readonly T[]): Promise<boolean> => {
    if (!ready || !record || !complete || locked.current) return false;
    const selected = new Set(items.map((item) => item.id));
    if (
      items.length < 2 ||
      selected.size !== items.length ||
      items.some((item) => !positions.has(item.id))
    )
      return false;
    // A filtered list only replaces its own slots in the global priority order.
    let index = 0;
    const service_ids = record.service_ids.map((id) =>
      selected.has(id) ? items[index++].id : id,
    );
    if (service_ids.every((id, index) => id === record.service_ids[index]))
      return true;
    const original = record;
    const current = generation.current;
    locked.current = true;
    setSaving(true);
    setError(null);
    setRecord({ ...record, service_ids });
    try {
      const saved = await updateServiceOrder(service_ids, record.etag);
      if (current === generation.current) {
        cacheRecord(saved);
        setRecord(saved);
      }
      return true;
    } catch (cause) {
      if (current === generation.current) {
        setRecord(original);
        setError(String(cause));
        // A fresh order/ETag is necessary after concurrent creates/deletes.
        try {
          const fresh = await getServiceOrder();
          if (current === generation.current) {
            cacheRecord(fresh);
            setRecord(fresh);
          }
        } catch {
          /* keep rollback and error */
        }
        if (current === generation.current) void onRefresh();
      }
      return false;
    } finally {
      locked.current = false;
      setSaving(false);
    }
  };
  return {
    ordered,
    hasOrder: record !== null,
    saving,
    error,
    complete,
    save,
    clearError: () => setError(null),
    reload: () => {
      setError(null);
      setRevision((value) => value + 1);
      void onRefresh();
    },
  };
}
