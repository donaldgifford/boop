// Filter chips for a list page: each active URL filter is a chip that
// removes itself, and "Add filter" offers presets.
import { FilterChip } from "@donaldgifford/design-system/blocks/filter-chip";
import { OptionHeading, OptionItem } from "@donaldgifford/design-system/blocks/option-rows";
import { Popover, PopoverContent, PopoverTrigger } from "@donaldgifford/design-system/components/popover";
import { useState } from "react";

export function RemovableChip({ name, value, onRemove }: { name: string; value: string; onRemove: () => void }) {
  return (
    <FilterChip
      name={name}
      value={
        <>
          {value}{" "}
          <span aria-hidden="true" className="ml-0.5 opacity-70">
            ×
          </span>
        </>
      }
      aria-label={`Remove filter ${name} = ${value}`}
      onClick={onRemove}
    />
  );
}

export interface Preset<P> {
  label: string;
  patch: P;
}

export function AddFilter<P>({ presets, onAdd }: { presets: readonly Preset<P>[]; onAdd: (patch: P) => void }) {
  const [open, setOpen] = useState(false);
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger render={<FilterChip />} />
      <PopoverContent align="start" className="w-56 gap-0 p-1">
        <OptionHeading>Add filter</OptionHeading>
        {presets.map((p) => (
          <OptionItem
            key={p.label}
            onClick={() => {
              setOpen(false);
              onAdd(p.patch);
            }}
          >
            {p.label}
          </OptionItem>
        ))}
      </PopoverContent>
    </Popover>
  );
}
