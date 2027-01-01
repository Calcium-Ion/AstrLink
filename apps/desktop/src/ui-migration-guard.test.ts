import { existsSync, readFileSync, readdirSync } from "node:fs";
import { fileURLToPath } from "node:url";

import { describe, expect, it } from "vitest";

const srcDirectory = fileURLToPath(new URL("./", import.meta.url));

/**
 * Pages migrated to the paper/hairline design system. Every file listed here is
 * held to the token scale; move a page onto the list as it is reworked so the
 * arbitrary values it used to carry cannot come back.
 */
const migratedSources = [
  "AccessTokenManager.tsx",
  "App.tsx",
  "AppErrorBoundary.tsx",
  "BillingOverview.tsx",
  "ConnectActivity.tsx",
  "ConnectBatchUpdateDialog.tsx",
  "ConnectDeviceDetail.tsx",
  "ConnectDeviceList.tsx",
  "ConnectDevices.tsx",
  "ConnectNetwork.tsx",
  "ConnectPairDialog.tsx",
  "ConnectScope.tsx",
  "ConnectSyncReviewDialog.tsx",
  "SyncSettings.tsx",
  "components/QRCode.tsx",
  "Overview.tsx",
  "AuditReviewer.tsx",
  "PageHeader.tsx",
  "RequestRecords.tsx",
  "RequestTrajectory.tsx",
  "RouteManager.tsx",
  "RoutingSettingsPanel.tsx",
  "SafetyPolicy.tsx",
  "TrajectoryInspector.tsx",
  "TrajectoryInspectorWindow.tsx",
  "ServiceManager.tsx",
  "ServiceModelsEditor.tsx",
  "ServiceOrderDialog.tsx",
  "ServicePackageGrid.tsx",
  "ServiceRiskBadge.tsx",
  "SubscriptionAccountRow.tsx",
  "SubscriptionAccountsView.tsx",
  "SettingsCenter.tsx",
  "AgentDebugSettings.tsx",
  "components/AppShell.tsx",
  "components/BreakdownRow.tsx",
  "components/ChoiceCard.tsx",
  "components/ConfirmDialog.tsx",
  "components/DataRow.tsx",
  "components/EmptyState.tsx",
  "components/Field.tsx",
  "components/FormMessage.tsx",
  "components/JsonTreeView.tsx",
  "components/LoadingState.tsx",
  "components/Metric.tsx",
  "components/ModelRedirectEditor.tsx",
  "components/Panel.tsx",
  "components/SectionKicker.tsx",
  "components/StatusDot.tsx",
];

function readSource(relativePath: string): string {
  return readFileSync(`${srcDirectory}/${relativePath}`, "utf8");
}

/**
 * Two effects need a gradient without painting a surface: the running shimmer
 * sweeps a fading band through text, and the scroll edge fade is an alpha
 * mask. Each stays inside its own utility.
 */
// Effects that may paint a gradient: the shimmer text, the scroll fades and
// the request sky's night backdrop, an illustration rather than UI chrome.
const gradientEffects =
  /^@utility (?:shimmer|scroll-fade-[xy]) \{$[\s\S]*?^\}$|^ {2}--sky-bg: radial-gradient\([\s\S]*?^ {2}\);$/gm;

function productionSources(): Array<[string, string]> {
  return readdirSync(srcDirectory)
    .filter(
      (name) =>
        (name.endsWith(".ts") || name.endsWith(".tsx")) &&
        !name.includes(".test."),
    )
    .map((name) => [name, readFileSync(`${srcDirectory}/${name}`, "utf8")]);
}

function componentizedPageSources(): Array<[string, string]> {
  return productionSources().filter(
    ([name]) => name.endsWith(".tsx") && name !== "WindowChrome.tsx",
  );
}

function uiPrimitiveSources(): Array<[string, string]> {
  return readdirSync(`${srcDirectory}/components/ui`)
    .filter((name) => name.endsWith(".tsx") && !name.includes(".test."))
    .map((name) => [
      `components/ui/${name}`,
      readFileSync(`${srcDirectory}/components/ui/${name}`, "utf8"),
    ]);
}

describe("shadcn migration guard", () => {
  it("declares the shared QR encoder as a desktop runtime dependency", () => {
    const manifest = JSON.parse(readSource("../package.json"));
    expect(manifest.dependencies["@rc-component/qrcode"]).toBeTruthy();
  });
  it("keeps the deleted legacy stylesheet and BEM hooks out of production pages", () => {
    expect(existsSync(`${srcDirectory}/styles.css`)).toBe(false);

    for (const [name, source] of productionSources()) {
      expect(source, name).not.toMatch(
        /\b(?:btn-primary|btn-secondary|btn-danger|token-dialog|workspace-card|form-message--|dot--)/,
      );
    }
  });

  it("keeps dark-mode variants out until AstrLink defines a dark theme", () => {
    for (const [name, source] of productionSources()) {
      expect(source, name).not.toContain("dark:");
    }
  });

  it("keeps browser-blocking dialogs out of desktop production code", () => {
    for (const [name, source] of productionSources()) {
      expect(source, name).not.toMatch(
        /(?:\bwindow\.)?\b(?:confirm|alert|prompt)\s*\(/,
      );
    }
  });

  it("uses the component layer for page-level form controls and tables", () => {
    for (const [name, source] of componentizedPageSources()) {
      expect(source, name).not.toMatch(
        /<(?:button|input|textarea|select|option|label|table|thead|tbody|tr|th|td|datalist)\b/,
      );
    }
  });
});

describe("paper/hairline design system", () => {
  it("locks the AstrLink semantic colors into the Tailwind theme", () => {
    const globals = readSource("styles/globals.css");

    expect(globals).toContain("--background: #ffffff;");
    expect(globals).toContain("--foreground: #1a2a3d;");
    expect(globals).toContain("--primary: #1d4d87;");
    expect(globals).toContain("--primary-hover: #16345c;");
    expect(globals).toContain("--destructive: #c2384f;");
    expect(globals).toContain("--success: #1f9d6b;");
    expect(globals).toContain("--warning: #d2911a;");
    expect(globals).toContain("--blocked: #9b4d73;");
    expect(globals).toContain("--violet: #2f6fe0;");
    expect(globals).toContain("--color-primary: var(--primary);");
    expect(globals).toContain("--color-success: var(--success);");
    expect(globals).toContain("--color-warning: var(--warning);");
    expect(globals).toContain("--color-blocked: var(--blocked);");
    expect(globals).toContain("--color-violet: var(--violet);");
  });

  it("keeps the logo palette separate from the UI blue and bans UI gradients", () => {
    const globals = readSource("styles/globals.css");
    const logo = readSource("assets/astrlink-logo.svg");

    // The logo navy and orbit colours are independent of the UI brand ink.
    expect(logo).toContain("#1F3C7D");
    expect(logo).toContain("#AFA8FE");
    expect(globals).toContain("--primary: #1d4d87;");
    expect(globals).toContain("--tide: #3b82f6;");
    expect(globals).toContain("--color-tide: var(--tide);");

    for (const [name, source] of [
      ["styles/globals.css", globals.replace(gradientEffects, "")] as const,
      ...migratedSources.map(
        (path) => [path, readSource(path)] as [string, string],
      ),
    ]) {
      expect(source, `${name} paints a gradient`).not.toMatch(
        /linear-gradient|radial-gradient|conic-gradient|\bbg-gradient-/,
      );
    }
  });

  it("keeps shared line heights on whole CSS pixels at the default scale", () => {
    const globals = readSource("styles/globals.css");
    for (const step of ["micro", "xs", "sm", "base", "lg", "xl", "2xl"]) {
      expect(globals, `--text-${step}`).toContain(`--text-${step}:`);
      const token = `--text-${step}--line-height`;
      const rem = globals.match(new RegExp(`${token}: ([\\d.]+)rem;`))?.[1];
      expect(Number.isInteger(Number(rem) * 16), token).toBe(true);
    }
    // Explicit leading overrides the font's default, e.g. a conversation
    // combines relaxed user text with default-height badges.
    for (const leading of ["tight", "snug", "normal", "relaxed"]) {
      expect(globals).toMatch(
        new RegExp(`--leading-${leading}: round\\(nearest, [\\d.]+em, 1px\\);`),
      );
    }
  });

  it("keeps a single radius scale", () => {
    const globals = readSource("styles/globals.css");
    // Cards, dialogs and list rows must all land on the same 8px cap, which is
    // also what legacy rounded-xl/2xl usages collapse onto.
    expect(globals).toContain("--radius-sm: 0.25rem;");
    expect(globals).toContain("--radius-md: 0.375rem;");
    expect(globals).toContain("--radius-lg: 0.5rem;");
    expect(globals).toContain("--radius-xl: 0.5rem;");
    expect(globals).toContain("--radius-2xl: 0.5rem;");
  });

  it("keeps card elevation flat so hairlines carry the hierarchy", () => {
    const globals = readSource("styles/globals.css");

    expect(globals).toContain("--shadow-card: none;");
    expect(globals).not.toMatch(/--shadow-card:\s*0 /);
  });

  it("keeps ad-hoc sizes, radii and shadows out of migrated sources", () => {
    for (const name of migratedSources) {
      const source = readSource(name);

      expect(source, `${name} uses an arbitrary font size`).not.toMatch(
        /\btext-\[/,
      );
      expect(source, `${name} uses an arbitrary radius`).not.toMatch(
        /\brounded-\[(?!inherit\])/,
      );
      expect(source, `${name} uses a one-off shadow`).not.toMatch(
        /\bshadow-\[/,
      );
    }
  });

  it("keeps the shared primitives on the token scale", () => {
    for (const [name, source] of uiPrimitiveSources()) {
      expect(source, `${name} uses an arbitrary font size`).not.toMatch(
        /\btext-\[/,
      );
      expect(source, `${name} uses an arbitrary radius`).not.toMatch(
        /\brounded-\[(?!inherit\])/,
      );
      expect(source, `${name} uses a one-off shadow`).not.toMatch(
        /\bshadow-\[/,
      );
    }
  });
});
