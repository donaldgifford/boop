// boop's states on the design system's Badge variants (DESIGN-0004 § Visual
// design). Enums are open, so an unknown value gets `muted`.
import { Badge, type BadgeProps } from "@donaldgifford/design-system/components/badge";

type Variant = NonNullable<BadgeProps["variant"]>;

const VARIANTS: Readonly<Record<string, Variant>> = {
  merged: "success",
  succeeded: "success",
  operational: "success",
  passing: "success",
  open: "info",
  running: "running",
  waiting: "warning",
  warned: "warning",
  "rate-limited": "warning",
  stalled: "warning",
  degraded: "warning",
  pending: "pending",
  "pending-approval": "pending",
  errored: "destructive",
  failed: "destructive",
  failing: "destructive",
  missed: "destructive",
  down: "destructive",
  closed: "ignored",
  ignored: "ignored",
  idle: "muted",
  skipped: "muted",
  timedout: "destructive",
  "waiting-budget": "warning",
};

// stateVariant matches case-insensitively: run outcomes arrive as
// "Succeeded", phases and states in lower case.
export function stateVariant(state: string): Variant {
  return VARIANTS[state.toLowerCase()] ?? "muted";
}

export function StateBadge({ state }: { state: string }) {
  return <Badge variant={stateVariant(state)}>{state}</Badge>;
}

const UPDATE_VARIANTS: Readonly<Record<string, Variant>> = { major: "warning", minor: "info", patch: "muted", digest: "muted", pin: "muted" };

export function UpdateTypeBadge({ type }: { type: string }) {
  return <Badge variant={UPDATE_VARIANTS[type] ?? "muted"}>{type}</Badge>;
}

// --- security (DESIGN-0013 § Shared vocabulary) ---
//
// Each map is on the package's existing variants, always with its text,
// and an unknown value falls back to `muted`.

export const SEVERITY_VARIANTS: Readonly<Record<string, Variant>> = { critical: "destructive", high: "warning", medium: "info", low: "muted", unknown: "muted" };
export const BUCKET_VARIANTS: Readonly<Record<string, Variant>> = {
  "fixed-by-open-pr": "success",
  "fixed-by-waiting-update": "pending",
  "fix-not-proposed": "warning",
  "no-fix": "ignored",
};
export const TIER_VARIANTS: Readonly<Record<string, Variant>> = { kev: "destructive", critical: "destructive", high: "warning", medium: "info", low: "muted", routine: "muted" };
export const FINDING_STATE_VARIANTS: Readonly<Record<string, Variant>> = { open: "info", resolved: "success", suppressed: "ignored" };
export const SOURCE_VARIANTS: Readonly<Record<string, Variant>> = { stale: "warning" };
export const POLICY_MODE_VARIANTS: Readonly<Record<string, Variant>> = { gate: "info", prioritize: "info", annotate: "muted", off: "ignored", fallback: "warning" };
export const RISK_VARIANTS: Readonly<Record<string, Variant>> = { high: "warning", medium: "info", low: "muted", unknown: "muted" };
// IMAGE_STATE_VARIANTS are an image's scan states (DESIGN-0012): only
// scanned has an SBOM; the rest say why there is none.
export const IMAGE_STATE_VARIANTS: Readonly<Record<string, Variant>> = { scanned: "success", empty: "warning", "too-large": "warning", "rate-limited": "warning", failed: "destructive" };
export const OUTCOME_VARIANTS: Readonly<Record<string, Variant>> = { clean: "success", "fixed-up": "info", reverted: "destructive", abandoned: "ignored" };

// variantOf is a value's variant in a map, case-insensitively, else muted.
export function variantOf(map: Readonly<Record<string, Variant>>, value: string): Variant {
  return Object.hasOwn(map, value.toLowerCase()) ? (map[value.toLowerCase()] ?? "muted") : "muted";
}

function MapBadge({ map, value }: { map: Readonly<Record<string, Variant>>; value: string }) {
  return <Badge variant={variantOf(map, value)}>{value}</Badge>;
}

export const SeverityBadge = ({ severity }: { severity: string }) => <MapBadge map={SEVERITY_VARIANTS} value={severity} />;
export const BucketBadge = ({ bucket }: { bucket: string }) => <MapBadge map={BUCKET_VARIANTS} value={bucket} />;
export const ImageStateBadge = ({ state }: { state: string }) => <MapBadge map={IMAGE_STATE_VARIANTS} value={state} />;
export const TierBadge = ({ tier }: { tier: string }) => <MapBadge map={TIER_VARIANTS} value={tier} />;
export const FindingStateBadge = ({ state }: { state: string }) => <MapBadge map={FINDING_STATE_VARIANTS} value={state} />;
export const PolicyModeBadge = ({ mode }: { mode: string }) => <MapBadge map={POLICY_MODE_VARIANTS} value={mode} />;
export const RiskBadge = ({ risk }: { risk: string }) => <MapBadge map={RISK_VARIANTS} value={risk} />;
export const OutcomeBadge = ({ outcome }: { outcome: string }) => <MapBadge map={OUTCOME_VARIANTS} value={outcome} />;
// CI_VARIANTS are a pull request's combined check state (DESIGN-0011 OQ3).
export const CI_VARIANTS: Readonly<Record<string, Variant>> = { success: "success", failure: "destructive", pending: "pending", none: "muted", unknown: "muted" };
export const CiBadge = ({ ci }: { ci: string }) => <MapBadge map={CI_VARIANTS} value={ci} />;

// SourceBadge names a finding source; a stale one says so in the warning
// tone.
export function SourceBadge({ source, stale = false }: { source: string; stale?: boolean }) {
  return <Badge variant={stale ? variantOf(SOURCE_VARIANTS, "stale") : "muted"}>{stale ? `${source} stale` : source}</Badge>;
}

// StaleBadge marks a source, a finding's report or a database as stale.
export const StaleBadge = () => <Badge variant={variantOf(SOURCE_VARIANTS, "stale")}>stale</Badge>;

// IMPORT_OUTCOME_VARIANTS are an import's outcomes (DESIGN-0008).
export const IMPORT_OUTCOME_VARIANTS: Readonly<Record<string, Variant>> = { applied: "success", rejected: "destructive" };
export const ImportOutcomeBadge = ({ outcome }: { outcome: string }) => <MapBadge map={IMPORT_OUTCOME_VARIANTS} value={outcome} />;

// KevBadge marks an advisory in CISA's known-exploited catalogue.
export function KevBadge() {
  return (
    <Badge variant="destructive" title="In CISA's Known Exploited Vulnerabilities catalogue">
      KEV
    </Badge>
  );
}
