import type { ReactNode } from "react";

export function AppShell({
  children,
  sidebar,
  sidebarCollapsed = false,
}: {
  children: ReactNode;
  sidebar: ReactNode;
  sidebarCollapsed?: boolean;
}) {
  // 204px gives the nav rows comfortable 12px gutters and keeps the footer
  // status + Settings + collapse controls on one line across locales.
  return (
    <div
      data-sidebar-collapsed={sidebarCollapsed}
      className="grid h-dvh grid-cols-[204px_minmax(0,1fr)] overflow-hidden bg-sidebar data-[sidebar-collapsed=true]:grid-cols-[56px_minmax(0,1fr)]"
    >
      {sidebar}
      <div className="min-h-0 min-w-0 pt-[var(--workspace-card-top)] pr-2 pb-2">
        <div className="h-full min-h-0 overflow-hidden rounded-lg border border-sidebar-border bg-background">
          {children}
        </div>
      </div>
    </div>
  );
}
