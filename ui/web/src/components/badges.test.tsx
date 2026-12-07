// The DOM must exist before the overlays and user-event load: keep this first.
import { withDOM } from "../../testing/dom";

import { describe, expect, test } from "bun:test";
import { cleanup, render } from "@testing-library/react";

import {
  BUCKET_VARIANTS,
  BucketBadge,
  CI_VARIANTS,
  FINDING_STATE_VARIANTS,
  IMAGE_STATE_VARIANTS,
  KevBadge,
  OUTCOME_VARIANTS,
  POLICY_MODE_VARIANTS,
  RISK_VARIANTS,
  SEVERITY_VARIANTS,
  SeverityBadge,
  SOURCE_VARIANTS,
  SourceBadge,
  TIER_VARIANTS,
  variantOf,
} from "./badges";

withDOM(cleanup);

// DESIGN-0013 § Shared vocabulary, value by value.
const WANT: [string, Readonly<Record<string, string>>, Record<string, string>][] = [
  ["severity", SEVERITY_VARIANTS, { critical: "destructive", high: "warning", medium: "info", low: "muted", unknown: "muted" }],
  ["bucket", BUCKET_VARIANTS, { "fixed-by-open-pr": "success", "fixed-by-waiting-update": "pending", "fix-not-proposed": "warning", "no-fix": "ignored" }],
  ["tier", TIER_VARIANTS, { kev: "destructive", critical: "destructive", high: "warning", medium: "info", low: "muted", routine: "muted" }],
  ["finding state", FINDING_STATE_VARIANTS, { open: "info", resolved: "success", suppressed: "ignored" }],
  ["source", SOURCE_VARIANTS, { stale: "warning" }],
  ["policy mode", POLICY_MODE_VARIANTS, { gate: "info", prioritize: "info", annotate: "muted", off: "ignored", fallback: "warning" }],
  ["risk", RISK_VARIANTS, { high: "warning", medium: "info", low: "muted", unknown: "muted" }],
  ["image state", IMAGE_STATE_VARIANTS, { scanned: "success", empty: "warning", "too-large": "warning", "rate-limited": "warning", failed: "destructive" }],
  ["outcome", OUTCOME_VARIANTS, { clean: "success", "fixed-up": "info", reverted: "destructive", abandoned: "ignored" }],
  ["ci", CI_VARIANTS, { success: "success", failure: "destructive", pending: "pending", none: "muted", unknown: "muted" }],
];

describe("security badge maps", () => {
  test.each(WANT)("%s: every value, and an unknown one is muted", (_name, map, want) => {
    expect({ ...map }).toEqual(want);
    for (const [value, variant] of Object.entries(want)) {
      expect(variantOf(map as never, value)).toBe(variant as never);
      expect(variantOf(map as never, value.toUpperCase())).toBe(variant as never);
    }
    expect(variantOf(map as never, "something-new")).toBe("muted");
    expect(variantOf(map as never, "constructor")).toBe("muted");
  });

  test("a badge always carries its text", () => {
    const { getByText } = render(
      <>
        <SeverityBadge severity="critical" />
        <SeverityBadge severity="catastrophic" />
        <BucketBadge bucket="no-fix" />
        <SourceBadge source="grype" stale />
        <SourceBadge source="trivy" />
        <KevBadge />
      </>,
    );
    expect(getByText("critical").getAttribute("data-variant")).toBe("destructive");
    expect(getByText("catastrophic").getAttribute("data-variant")).toBe("muted");
    expect(getByText("no-fix").getAttribute("data-variant")).toBe("ignored");
    expect(getByText("grype stale").getAttribute("data-variant")).toBe("warning");
    expect(getByText("trivy").getAttribute("data-variant")).toBe("muted");
    expect(getByText("KEV").getAttribute("data-variant")).toBe("destructive");
  });
});
