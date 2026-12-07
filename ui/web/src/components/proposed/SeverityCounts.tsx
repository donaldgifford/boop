// SeverityCounts is proposed for @donaldgifford/design-system (IMPL-0007
// 18.1, DESIGN-0013 § New components). It is built here first on the
// current release; when a release carries it, boop's pin moves and this
// copy is deleted.
import { cn } from "@donaldgifford/design-system/lib/utils";
import { IconBox } from "@tabler/icons-react";

// SEVERITIES are the counted severities, most severe first, with the
// letter each is written with and the status token it takes. Severity is
// never shown by colour alone: the letter carries it.
export const SEVERITIES = [
  { key: "critical", letter: "C", tone: "text-destructive" },
  { key: "high", letter: "H", tone: "text-warning" },
  { key: "medium", letter: "M", tone: "text-info" },
  { key: "low", letter: "L", tone: "text-muted-foreground" },
  { key: "unknown", letter: "U", tone: "text-muted-foreground" },
] as const;

export type CountedSeverity = (typeof SEVERITIES)[number]["key"];
export type SeverityTally = Partial<Record<CountedSeverity, number>>;

export interface SeverityCountsProps {
  /** Counts by severity; zero and absent severities are left out. */
  counts: SeverityTally;
  /** Marks the counts as an image's (DESIGN-0012): an icon before them. */
  image?: boolean | undefined;
  /** What would remain after the change, written after the counts. */
  remains?: SeverityTally | undefined;
  /** Shown when every count is zero; nothing by default. */
  empty?: string | undefined;
  className?: string | undefined;
}

// tally is a severity count as letters ("2C 1H") and words ("2 critical,
// 1 high"), skipping zeros.
export function tally(counts: SeverityTally): { short: string; long: string } {
  const present = SEVERITIES.filter((s) => (counts[s.key] ?? 0) > 0);
  return {
    short: present.map((s) => `${counts[s.key]}${s.letter}`).join(" "),
    long: present.map((s) => `${counts[s.key]} ${s.key}`).join(", "),
  };
}

/**
 * Counts by severity on one line, in mono: `2C 1H 4M`. Each count is
 * its number and letter in its severity's status tone; a screen reader
 * hears the words instead. An image mark and a "remains" figure are
 * optional.
 */
export function SeverityCounts({ counts, image = false, remains, empty, className }: SeverityCountsProps) {
  const { long } = tally(counts);
  const rest = remains ? tally(remains) : undefined;
  if (long === "" && !rest?.long) {
    return empty ? <span className={cn("font-mono text-xs text-muted-foreground", className)}>{empty}</span> : null;
  }
  const spoken = `${image ? "image: " : ""}${long || "none"}${rest?.long ? `; remains ${rest.long}` : ""}`;
  return (
    <span data-slot="severity-counts" className={cn("inline-flex items-center gap-1.5 font-mono text-xs tabular-nums", className)}>
      <span className="sr-only">{spoken}</span>
      <span aria-hidden="true" className="inline-flex items-center gap-1.5">
        {image ? <IconBox data-slot="severity-counts-image" className="size-3.5 text-muted-foreground" /> : null}
        <Letters counts={counts} />
        {rest?.long ? (
          <span className="inline-flex items-center gap-1.5 text-muted-foreground">
            remains <Letters counts={remains ?? {}} />
          </span>
        ) : null}
      </span>
    </span>
  );
}

function Letters({ counts }: { counts: SeverityTally }) {
  return (
    <>
      {SEVERITIES.filter((s) => (counts[s.key] ?? 0) > 0).map((s) => (
        <span key={s.key} data-severity={s.key} className={s.tone}>
          {counts[s.key]}
          {s.letter}
        </span>
      ))}
    </>
  );
}
