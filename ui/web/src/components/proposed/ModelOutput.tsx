// ModelOutput is proposed for @donaldgifford/design-system (IMPL-0007
// 18.1, DESIGN-0013 § New components, § Text that boopd did not write).
// It is built here first on the current release; when a release carries
// it, boop's pin moves and this copy is deleted.
import { cn } from "@donaldgifford/design-system/lib/utils";
import { IconSparkles } from "@tabler/icons-react";

export interface ModelOutputProps {
  /** The model that wrote it. */
  model: string;
  /** The prompt's version. */
  promptVersion: string;
  /** The statements, each a paragraph. Plain text only: never markup. */
  text: string | readonly string[];
  /** Characters kept per statement; the rest is cut with an ellipsis. */
  maxLength?: number | undefined;
  className?: string | undefined;
}

export const modelOutputMaxLength = 2000;

/**
 * A framed block for a model's text. The frame always carries the label
 * "model output", the model and the prompt version, so the text is never
 * mistaken for boop's own. The statements are rendered as text nodes;
 * the component takes strings, not children, so nothing can pass markup
 * in. It belongs in a panel or a page body, never in a table cell, a
 * tooltip or a title, where the frame would be lost.
 */
export function ModelOutput({ model, promptVersion, text, maxLength = modelOutputMaxLength, className }: ModelOutputProps) {
  const statements = (typeof text === "string" ? [text] : text).filter((s) => s.trim() !== "");
  return (
    <figure data-slot="model-output" className={cn("m-0 overflow-hidden rounded-lg border border-dashed bg-muted/40", className)}>
      <figcaption className="flex flex-wrap items-center gap-x-2 gap-y-0.5 border-b border-dashed px-3 py-1.5 text-xs text-muted-foreground">
        <IconSparkles aria-hidden="true" className="size-3.5" />
        <span className="font-medium uppercase tracking-(--label-tracking)">model output</span>
        <span className="font-mono">{model}</span>
        <span className="font-mono">prompt {promptVersion}</span>
      </figcaption>
      {/* min-w-0 and wrap-anywhere: an unbroken statement wraps inside the frame, never widens it. */}
      <div className="grid min-w-0 gap-2 px-3 py-2 text-sm">
        {statements.length > 0 ? (
          statements.map((s, i) => (
            <p key={i} className="m-0 whitespace-pre-wrap wrap-anywhere">
              {clip(stripBidi(s), maxLength)}
            </p>
          ))
        ) : (
          <p className="m-0 text-muted-foreground">No statements.</p>
        )}
      </div>
    </figure>
  );
}

// Bidirectional controls (LRE, RLE, PDF, LRO, RLO, LRI, RLI, FSI, PDI,
// LRM, RLM, ALM) can make a statement display other than it reads.
const BIDI_CONTROLS = /[\u202a-\u202e\u2066-\u2069\u200e\u200f\u061c]/g;

/** stripBidi removes bidirectional control characters from model text. */
export function stripBidi(s: string): string {
  return s.replace(BIDI_CONTROLS, "");
}

function clip(s: string, max: number): string {
  return s.length > max ? `${s.slice(0, Math.max(0, max - 1))}…` : s;
}
