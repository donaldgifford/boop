// SlotMeter is proposed for @donaldgifford/design-system (IMPL-0007
// 18.1, DESIGN-0013 § New components). It is built here first on the
// current release; when a release carries it, boop's pin moves and this
// copy is deleted.
import { cn } from "@donaldgifford/design-system/lib/utils";

export interface SlotMeterProps {
  /** Slots in use. */
  filled: number;
  /** Every slot, the reserved ones included. */
  slots: number;
  /** Of `slots`, how many are held for routine updates; they are drawn last. */
  reserved?: number | undefined;
  /** Candidates beyond the slots, waiting for one to free. */
  overflow?: number | undefined;
  /** The accessible name: what the slots are for. */
  label: string;
  className?: string | undefined;
}

// slotText is the meter's reading in words.
export function slotText({ filled, slots, reserved = 0, overflow = 0 }: Pick<SlotMeterProps, "filled" | "slots" | "reserved" | "overflow">): string {
  const parts = [`${filled} of ${slots} slots filled`];
  if (reserved > 0) parts.push(`${reserved} reserved for routine`);
  if (overflow > 0) parts.push(`${overflow} over`);
  return parts.join(", ");
}

/**
 * Filled and free slots as a row of cells: filled cells take the info
 * tone, free ones are outlined, the reserved routine slots are dashed
 * and come last. The figure after it says `3/5`, and `+2` in the warning
 * tone when candidates overflow. The whole is one `meter`.
 */
export function SlotMeter({ filled, slots, reserved = 0, overflow = 0, label, className }: SlotMeterProps) {
  const total = Math.max(0, Math.floor(slots));
  const used = Math.max(0, Math.min(total, Math.floor(filled)));
  const held = Math.max(0, Math.min(total, Math.floor(reserved)));
  const over = Math.max(0, Math.floor(overflow));
  return (
    <div data-slot="slot-meter" className={cn("flex items-center gap-2", className)}>
      {/* biome-ignore lint/a11y/useSemanticElements: a native meter cannot draw cells */}
      <div
        role="meter"
        aria-label={label}
        aria-valuemin={0}
        aria-valuemax={total}
        aria-valuenow={used}
        aria-valuetext={slotText({ filled: used, slots: total, reserved: held, overflow: over })}
        className="flex items-center gap-0.5"
      >
        {Array.from({ length: total }, (_, i) => {
          const isReserved = i >= total - held;
          const isFilled = i < used;
          return (
            <span
              key={i}
              data-slot="slot"
              data-state={isFilled ? "filled" : "free"}
              data-reserved={isReserved ? "" : undefined}
              className={cn("size-2.5 rounded-xs border", isFilled ? "border-info bg-info" : "border-border bg-transparent", isReserved && "border-dashed")}
            />
          );
        })}
      </div>
      <span aria-hidden="true" className="font-mono text-xs tabular-nums">
        {used}/{total}
        {over > 0 ? <span className="ml-1 text-warning">+{over}</span> : null}
      </span>
    </div>
  );
}
