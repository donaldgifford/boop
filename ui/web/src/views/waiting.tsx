import { FilterBar } from "@donaldgifford/design-system/blocks/filter-bar";
import { PageHeader } from "@donaldgifford/design-system/blocks/page-header";
import { SegmentedControl } from "@donaldgifford/design-system/blocks/segmented-control";
import { useSearch } from "@tanstack/react-router";

import { useCapabilities, useDashboardItems } from "../api/queries";
import { AddFilter, type Preset, RemovableChip } from "../components/chips";
import { PageControls, parseScopeSearch, type ScopeSearch } from "../components/PageControls";
import { text, useSearchPatch } from "../components/search";
import { WaitingSections } from "../components/waiting";

// WaitingSearch is the page's URL: the scope, how long an item has
// waited at least, in days, and with effects on the most severe fix at
// least.
export interface WaitingSearch extends ScopeSearch {
  waiting?: number | undefined;
  fixes_severity?: string | undefined;
}

const WAITING = [
  { value: "0", label: "Any" },
  { value: "7", label: "> 7 d" },
  { value: "30", label: "> 30 d" },
  { value: "90", label: "> 90 d" },
] as const;

export function parseWaitingSearch(search: Record<string, unknown>): WaitingSearch {
  const out: WaitingSearch = parseScopeSearch(search);
  const days = Number(search.waiting);
  if (Number.isInteger(days) && days > 0) out.waiting = days;
  const fixes = text(search.fixes_severity);
  if (fixes) out.fixes_severity = fixes;
  return out;
}

// PRESETS make "waiting criticals" one click (DESIGN-0013 § Waiting).
const PRESETS: readonly Preset<Partial<WaitingSearch>>[] = [
  { label: "fixes a critical", patch: { fixes_severity: "critical" } },
  { label: "fixes high or worse", patch: { fixes_severity: "high" } },
  { label: "fixes anything", patch: { fixes_severity: "unknown" } },
];

// WaitingView is every unticked Dependency Dashboard item in scope,
// grouped by the dashboard's sections.
export function WaitingView() {
  const search = useSearch({ strict: false }) as WaitingSearch;
  const patch = useSearchPatch<WaitingSearch>();
  const { effects, policy } = useCapabilities();
  const fixes = effects ? search.fixes_severity : undefined;
  const list = useDashboardItems({ owner: search.owner, waiting_longer_than: search.waiting, fixes_severity: fixes });
  return (
    <>
      <PageHeader title="Waiting" description="Dependency Dashboard items waiting on a person or a schedule" actions={<PageControls range={false} />} />
      <div className="flex flex-wrap items-center gap-3">
        <SegmentedControl
          label="Waiting longer than"
          value={String(search.waiting ?? 0)}
          options={WAITING.map((w) => ({ value: w.value, label: w.label }))}
          onValueChange={(next) => patch({ waiting: next === "0" ? undefined : Number(next) })}
        />
        {effects ? (
          <FilterBar className="flex-1" {...(fixes ? { onClear: () => patch({ fixes_severity: undefined }) } : {})}>
            {fixes ? <RemovableChip name="fixes_severity" value={fixes} onRemove={() => patch({ fixes_severity: undefined })} /> : null}
            <AddFilter presets={PRESETS} onAdd={patch} />
          </FilterBar>
        ) : null}
      </div>
      <WaitingSections list={list} showRepo effects={effects} policy={policy} />
    </>
  );
}
