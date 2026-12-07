import {
  IconActivity,
  IconChartDots,
  IconClock,
  IconDatabaseImport,
  IconGitPullRequest,
  IconHeartbeat,
  IconLayoutGrid,
  IconList,
  IconPackage,
  IconPlayerPlay,
  IconPlugConnected,
  IconScale,
  IconShieldExclamation,
  IconWebhook,
  type TablerIcon,
} from "@tabler/icons-react";

import type { Capabilities, Capability } from "../api/queries";

// The sidebar is one array (DESIGN-0004 § Visual design), so a page adds
// its entry by editing data, not markup.
export type NavGroup = "FLEET" | "SECURITY" | "ACTIVITY" | "SYSTEM";

export type AppPath = "/" | "/pulls" | "/waiting" | "/packages" | "/repositories" | "/findings" | "/policy" | "/runs" | "/events" | "/deliveries" | "/imports" | "/sources" | "/assessment" | "/status";

export interface NavItem {
  group: NavGroup;
  label: string;
  to: AppPath;
  icon: TablerIcon;
  // capability is the feature the entry needs (DESIGN-0013 §
  // Capabilities), or a list of which any one will do; an entry without
  // one is always shown.
  capability?: Capability | readonly Capability[];
  // operator marks an entry for operators only: the page is fleet-wide
  // and the API answers anyone else 403.
  operator?: boolean;
}

export const NAV: readonly NavItem[] = [
  { group: "FLEET", label: "Estate", to: "/", icon: IconLayoutGrid },
  { group: "FLEET", label: "Pull requests", to: "/pulls", icon: IconGitPullRequest },
  { group: "FLEET", label: "Waiting", to: "/waiting", icon: IconClock },
  { group: "FLEET", label: "Packages", to: "/packages", icon: IconPackage },
  { group: "FLEET", label: "Repositories", to: "/repositories", icon: IconList },
  { group: "SECURITY", label: "Findings", to: "/findings", icon: IconShieldExclamation, capability: "findings" },
  { group: "SECURITY", label: "Policy", to: "/policy", icon: IconScale, capability: "policy" },
  { group: "ACTIVITY", label: "Runs", to: "/runs", icon: IconPlayerPlay },
  { group: "ACTIVITY", label: "Events", to: "/events", icon: IconActivity },
  { group: "ACTIVITY", label: "Deliveries", to: "/deliveries", icon: IconWebhook },
  { group: "ACTIVITY", label: "Imports", to: "/imports", icon: IconDatabaseImport, capability: "imports" },
  // Sources lists the import sources and, below them, boopd's scanners.
  { group: "SYSTEM", label: "Sources", to: "/sources", icon: IconPlugConnected, capability: ["imports", "scans"] },
  // The classifier eval (DESIGN-0013 § Assessment eval), operators only.
  { group: "SYSTEM", label: "Assessment eval", to: "/assessment", icon: IconChartDots, capability: "assessment", operator: true },
  { group: "SYSTEM", label: "Status", to: "/status", icon: IconHeartbeat },
];

export const GROUP_LABELS: Record<NavGroup, string> = { FLEET: "Fleet", SECURITY: "Security", ACTIVITY: "Activity", SYSTEM: "System" };

const groupOrder: readonly NavGroup[] = ["FLEET", "SECURITY", "ACTIVITY", "SYSTEM"];

// navFor is the entries the deployment's capabilities allow, and the
// operators' entries for an operator: with every capability off, the nav
// is as it was before them.
export function navFor(caps: Capabilities, operator = false): NavItem[] {
  return NAV.filter((n) => allows(caps, n.capability) && (operator || n.operator !== true));
}

// allows is whether caps turn on a capability, or any one of a list.
export function allows(caps: Capabilities, need: Capability | readonly Capability[] | undefined): boolean {
  if (need === undefined) return true;
  return typeof need === "string" ? caps[need as Capability] : need.some((c) => caps[c]);
}

export function navGroups(items: readonly NavItem[]): [NavGroup, NavItem[]][] {
  return groupOrder.map((g): [NavGroup, NavItem[]] => [g, items.filter((i) => i.group === g)]).filter(([, is]) => is.length > 0);
}

// DETAIL_SECTIONS are detail paths that sit under another section's
// entry: an advisory is reached from Findings.
const DETAIL_SECTIONS: readonly { prefix: string; section: AppPath }[] = [{ prefix: "/advisories", section: "/findings" }];

// sectionFor is the nav entry a path belongs to: its own, or its
// section's for a detail page (/repositories/42 is under Repositories).
export function sectionFor(pathname: string): NavItem | undefined {
  return sectionAndBase(pathname)?.item;
}

function sectionAndBase(pathname: string): { item: NavItem; base: string } | undefined {
  const exact = NAV.find((n) => n.to === pathname);
  if (exact) return { item: exact, base: exact.to };
  const alias = DETAIL_SECTIONS.find((d) => pathname.startsWith(`${d.prefix}/`));
  const aliased = alias ? NAV.find((n) => n.to === alias.section) : undefined;
  if (alias && aliased) return { item: aliased, base: alias.prefix };
  const item = NAV.filter((n) => n.to !== "/" && pathname.startsWith(`${n.to}/`)).sort((a, b) => b.to.length - a.to.length)[0];
  return item ? { item, base: item.to } : undefined;
}

export function labelFor(pathname: string): string {
  return sectionFor(pathname)?.label ?? "boop";
}

// Crumb is one breadcrumb: a link when `to` is set, else the current page.
export interface Crumb {
  label: string;
  to?: AppPath;
}

// crumbsFor is the trail for a path: the section, then the detail's last
// segment (decoded, as text) under it.
export function crumbsFor(pathname: string): Crumb[] {
  const found = sectionAndBase(pathname);
  if (!found) return [{ label: "boop" }];
  const { item: section, base } = found;
  if (section.to === pathname) return [{ label: section.label }];
  const rest = pathname.slice(base.length + 1).split("/").filter(Boolean);
  const last = rest.at(-1) ?? "";
  let detail = last;
  try {
    detail = decodeURIComponent(last);
  } catch {
    // Keep the raw segment.
  }
  return [{ label: section.label, to: section.to }, { label: detail }];
}
