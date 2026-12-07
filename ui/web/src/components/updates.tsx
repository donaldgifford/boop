import type { Schemas } from "../api/client";
import { UpdateTypeBadge } from "./badges";
import { Fixes, Introduces, isImageEffect, unknownReason } from "./effects";
import { clip } from "./untrusted";

// UpdateRow is one branch update: package, from → to, type and purl.
// boop's own (DESIGN-0004 § Independence): it is about Renovate updates.
export function UpdateRow({ update }: { update: Schemas["Update"] }) {
  return (
    <li className="rounded-lg border px-3 py-2">
      <div className="flex items-center justify-between gap-2">
        <span className="font-mono text-xs">{update.package_name}</span>
        <UpdateTypeBadge type={update.update_type} />
      </div>
      <div className="mt-1 font-mono text-xs">
        <span className="text-muted-foreground">{update.from_version} →</span> {update.to_version}
      </div>
      {update.purl_to ? <div className="mt-1 truncate font-mono text-label text-muted-foreground">{update.purl_to}</div> : null}
      {update.effect ? <UpdateEffect update={update} effect={update.effect} /> : null}
    </li>
  );
}

// UpdateSummary is a pull request's first update on one line, with a
// count of the rest.
export function UpdateSummary({ updates, fallback }: { updates: readonly Schemas["Update"][]; fallback: string }) {
  const [first, ...rest] = updates;
  if (!first) return <>{fallback}</>;
  return (
    <span className="font-mono text-xs">
      {first.package_name} <span className="text-muted-foreground">{first.from_version} →</span> {first.to_version}
      {rest.length > 0 ? <span className="text-muted-foreground"> +{rest.length}</span> : null}
    </span>
  );
}

// UpdateEffect is what one update fixes and introduces, with effects on
// (DESIGN-0009); an image update's with the image mark, what remains and
// its summary (DESIGN-0012).
function UpdateEffect({ update, effect }: { update: Schemas["Update"]; effect: Schemas["UpdateEffect"] }) {
  const unknown = effect.state !== "known";
  const image = isImageEffect(effect);
  return (
    <div className="mt-1 flex flex-wrap items-center gap-2 text-xs">
      <span className="text-muted-foreground">fixes</span>
      <Fixes fixes={effect.fixes} unknown={unknown} reason={unknown ? unknownReason([update]) : undefined} image={image} remains={image ? effect.remains : undefined} empty="nothing known" />
      <Introduces introduces={effect.introduces} />
      {image && !unknown && effect.summary ? <span className="text-muted-foreground">{clip(effect.summary, 120)}</span> : null}
    </div>
  );
}
