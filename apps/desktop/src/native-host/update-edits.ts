let readMainWindow: (() => boolean) | undefined;

// The probe also covers the interval between a local edit and its IPC acknowledgement.
export function updateProbeDirty(label: string | undefined) {
  if (!label || (label === "main" && (readMainWindow?.() ?? true))) return true;
  // Client setup, plugin, metadata and tool dialogs may have local drafts
  // independent of the page's save action. Never dismiss one for an update.
  return (
    typeof document !== "undefined" &&
    Boolean(
      document.querySelector(
        '[role="dialog"]:not([data-state="closed"]), [role="alertdialog"]:not([data-state="closed"]), dialog[open], [data-plugin] :is(input,textarea,[contenteditable="true"],iframe)',
      ),
    )
  );
}

export class EditorActivity {
  private readonly sources = new Set<string>();
  private acknowledged?: boolean;
  private sending = false;
  private active = false;
  private retry?: ReturnType<typeof setTimeout>;

  constructor(private report: (dirty: boolean) => Promise<void>) {}

  has(source?: string) {
    return source === undefined
      ? this.sources.size > 0
      : this.sources.has(source);
  }

  readonly source = (name: string) => (dirty: boolean) => {
    if (dirty) this.sources.add(name);
    else this.sources.delete(name);
    void this.sync();
  };

  watch() {
    this.active = true;
    const probe = () =>
      this.has() || this.sending || this.acknowledged !== false;
    readMainWindow = probe;
    void this.sync();
    return () => {
      if (readMainWindow === probe) readMainWindow = undefined;
      this.active = false;
      clearTimeout(this.retry);
    };
  }

  private async sync() {
    const dirty = this.has();
    if (!this.active || this.sending || this.acknowledged === dirty) return;
    clearTimeout(this.retry);
    this.sending = true;
    try {
      await this.report(dirty);
      this.acknowledged = dirty;
    } catch {
      // Delivery may have succeeded even when the response was lost.
      this.acknowledged = undefined;
      if (this.active) this.retry = setTimeout(() => void this.sync(), 500);
      return;
    } finally {
      this.sending = false;
    }
    if (this.has() !== dirty) void this.sync();
  }
}
