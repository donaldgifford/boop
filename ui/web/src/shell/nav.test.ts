import { describe, expect, test } from "bun:test";

import { noCapabilities } from "../api/queries";
import { allows, crumbsFor, labelFor, NAV, navFor, navGroups, sectionFor } from "./nav";

// The nav before any capability: with every one off it must be exactly
// this (DESIGN-0013 § Capabilities).
const BEFORE = ["Estate", "Pull requests", "Waiting", "Packages", "Repositories", "Runs", "Events", "Deliveries", "Status"];

describe("nav", () => {
  test("groups keep FLEET, SECURITY, ACTIVITY, SYSTEM order and every entry", () => {
    const groups = navGroups(NAV);
    expect(groups.map(([g]) => g)).toEqual(["FLEET", "SECURITY", "ACTIVITY", "SYSTEM"]);
    expect(groups.flatMap(([, items]) => items)).toHaveLength(NAV.length);
  });

  test("with every capability off the nav is today's: three groups, no Security", () => {
    const groups = navGroups(navFor(noCapabilities));
    expect(groups.map(([g]) => g)).toEqual(["FLEET", "ACTIVITY", "SYSTEM"]);
    expect(groups.flatMap(([, items]) => items.map((i) => i.label))).toEqual(BEFORE);
  });

  test("findings on adds the Security group with Findings, between Fleet and Activity", () => {
    const groups = navGroups(navFor({ ...noCapabilities, findings: true }));
    expect(groups.map(([g]) => g)).toEqual(["FLEET", "SECURITY", "ACTIVITY", "SYSTEM"]);
    expect(groups.find(([g]) => g === "SECURITY")?.[1].map((i) => i.label)).toEqual(["Findings"]);
    // scans alone shows no Security entry: Findings needs findings. It
    // does show Sources, for the scanners' health (DESIGN-0013 OQ10).
    const scans = navGroups(navFor({ ...noCapabilities, scans: true }));
    expect(scans.map(([g]) => g)).toEqual(["FLEET", "ACTIVITY", "SYSTEM"]);
    expect(scans.find(([g]) => g === "SYSTEM")?.[1].map((i) => i.label)).toEqual(["Sources", "Status"]);
  });

  test("imports on adds Imports under Activity and Sources under System", () => {
    const groups = navGroups(navFor({ ...noCapabilities, imports: true }));
    expect(groups.find(([g]) => g === "ACTIVITY")?.[1].map((i) => i.label)).toEqual(["Runs", "Events", "Deliveries", "Imports"]);
    expect(groups.find(([g]) => g === "SYSTEM")?.[1].map((i) => i.label)).toEqual(["Sources", "Status"]);
    expect(groups.map(([g]) => g)).not.toContain("SECURITY");
  });

  test("allows: one capability, any of a list, or none needed", () => {
    expect(allows(noCapabilities, undefined)).toBe(true);
    expect(allows(noCapabilities, "imports")).toBe(false);
    expect(allows({ ...noCapabilities, scans: true }, ["imports", "scans"])).toBe(true);
    expect(allows(noCapabilities, ["imports", "scans"])).toBe(false);
  });

  test("a pull request page sits under Pull requests", () => {
    expect(sectionFor("/pulls/7/42")?.to).toBe("/pulls");
    expect(crumbsFor("/pulls/7/42")[0]).toEqual({ label: "Pull requests", to: "/pulls" });
  });

  test("an advisory sits under Findings", () => {
    expect(sectionFor("/advisories/CVE-2024-1234")?.to).toBe("/findings");
    expect(crumbsFor("/advisories/GHSA-abcd-efgh-ijkl")).toEqual([{ label: "Findings", to: "/findings" }, { label: "GHSA-abcd-efgh-ijkl" }]);
    expect(crumbsFor("/findings")).toEqual([{ label: "Findings" }]);
  });

  test("a detail page belongs to its section, never to the estate", () => {
    expect(sectionFor("/repositories/42")?.to).toBe("/repositories");
    expect(sectionFor("/packages/pkg%3Anpm%2Flodash")?.to).toBe("/packages");
    expect(sectionFor("/nope")).toBeUndefined();
    expect(labelFor("/runs")).toBe("Runs");
    expect(labelFor("/nope")).toBe("boop");
  });

  test("crumbs: the section, then the decoded detail", () => {
    expect(crumbsFor("/")).toEqual([{ label: "Estate" }]);
    expect(crumbsFor("/repositories/42")).toEqual([{ label: "Repositories", to: "/repositories" }, { label: "42" }]);
    expect(crumbsFor("/packages/pkg%3Anpm%2Flodash")).toEqual([{ label: "Packages", to: "/packages" }, { label: "pkg:npm/lodash" }]);
    expect(crumbsFor("/packages/%E0%A4%A")).toEqual([{ label: "Packages", to: "/packages" }, { label: "%E0%A4%A" }]);
  });
});
