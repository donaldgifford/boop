// One platform image (DESIGN-0012, DESIGN-0013 § Packages): the Image
// card, read from GET /images/{digest}.
import { DetailsGrid } from "@donaldgifford/design-system/blocks/details-grid";
import { ErrorState } from "@donaldgifford/design-system/blocks/error-state";
import { InlineEmpty, InlineLoading } from "@donaldgifford/design-system/blocks/inline-state";
import { SeverityCounts } from "@donaldgifford/design-system/blocks/severity-counts";
import { Time } from "@donaldgifford/design-system/blocks/time";
import { Button } from "@donaldgifford/design-system/components/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@donaldgifford/design-system/components/card";
import { ApiError } from "@donaldgifford/design-system/lib/errors";
import { IconDownload } from "@tabler/icons-react";

import type { Schemas } from "../api/client";
import { imageSbomPath, isDigest, useImage } from "../api/queries";
import { count } from "../lib/format";
import { ImageStateBadge } from "./badges";
import { EffectCounts, severityTally } from "./effects";
import { clip } from "./untrusted";

// bytes is a size in binary units, one decimal past a KiB.
export function bytes(n: number): string {
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  let v = n;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return i === 0 ? `${v} B` : `${v.toFixed(1)} ${units[i]}`;
}

// shortDigest is a digest's algorithm and first twelve characters, as
// registries show it.
export const shortDigest = (d: string) => {
  const [alg, hex] = d.split(":");
  return hex ? `${alg}:${hex.slice(0, 12)}` : clip(d, 24);
};

// referenceText is a reference as it is pulled: a digest after "@", a
// tag after ":".
const referenceText = (r: Schemas["ImageReference"]) => clip(`${r.repository}${isDigest(r.reference) ? "@" : ":"}${r.reference}`, 160);

const MAX_REFERENCES = 5;

// ImageCard is one image's state, digest, platform, size, components and
// counts by severity, with its SBOM when it was scanned. A side with no
// digest, or an image boopd has no record of, says so.
export function ImageCard({ digest, title }: { digest: string | undefined; title: string }) {
  const known = digest !== undefined && isDigest(digest);
  return (
    <Card>
      <CardHeader>
        <CardTitle render={<h3 />}>{title}</CardTitle>
        <CardDescription>
          {known ? (
            <span className="font-mono" title={digest}>
              {shortDigest(digest)}
            </span>
          ) : (
            "no digest known"
          )}
        </CardDescription>
      </CardHeader>
      <CardContent>{known ? <ImageBody digest={digest} title={title} /> : <InlineEmpty>boopd did not resolve this side to an image.</InlineEmpty>}</CardContent>
    </Card>
  );
}

function ImageBody({ digest, title }: { digest: string; title: string }) {
  const img = useImage(digest);
  if (img.isError) {
    if (img.error instanceof ApiError && img.error.status === 404) return <InlineEmpty>boopd has no record of this image yet.</InlineEmpty>;
    return <ErrorState error={img.error} onRetry={() => void img.refetch()} />;
  }
  if (!img.data) return <InlineLoading />;
  return <ImageDetails image={img.data} title={title} />;
}

// ImageDetails is an image as the API gives it; title names it to a
// screen reader beside another image's card.
export function ImageDetails({ image, title }: { image: Schemas["ImageDetail"]; title: string }) {
  const refs = image.references.slice(0, MAX_REFERENCES);
  const more = image.references.length - refs.length;
  return (
    <div className="grid gap-3">
      <DetailsGrid
        layout="list"
        items={[
          {
            label: "State",
            value: (
              <span className="flex flex-wrap items-center gap-1.5">
                <ImageStateBadge state={image.state} />
                {image.retry_at ? (
                  <span className="text-xs text-muted-foreground">
                    tried again <Time iso={image.retry_at} style="relative" />
                  </span>
                ) : null}
              </span>
            ),
          },
          { label: "Digest", value: <span className="font-mono text-xs break-all">{image.digest}</span> },
          { label: "Repository", value: <span className="font-mono text-xs break-all">{clip(image.repository, 200)}</span> },
          { label: "Platform", value: <span className="font-mono text-xs">{clip(image.platform, 40)}</span> },
          { label: "Size", value: <span className="font-mono text-xs">{bytes(image.size_bytes)}</span> },
          { label: "Components", value: <span className="font-mono text-xs">{count(image.component_count)}</span> },
          { label: "Distribution", value: <span className="font-mono text-xs">{image.distro ? clip(image.distro, 60) : "—"}</span> },
          { label: "Scanned", value: <Time iso={image.scanned_at} /> },
          {
            label: "Vulnerabilities",
            value: image.counts ? <EffectCounts counts={severityTally(image.counts)} image empty="none known" /> : <span className="text-muted-foreground">not matched yet</span>,
          },
          ...(image.counts ? [{ label: "In the base image", value: <SeverityCounts counts={severityTally(image.base_counts)} empty="none" /> }] : []),
          { label: "Database", value: <span className="font-mono text-xs">{image.db_version ? clip(image.db_version, 60) : "—"}</span> },
          {
            label: "References",
            value:
              refs.length > 0 ? (
                <ul className="grid gap-0.5">
                  {refs.map((r) => (
                    <li key={`${r.repository}:${r.reference}:${r.platform}`} className="font-mono text-xs break-all">
                      {referenceText(r)}
                    </li>
                  ))}
                  {more > 0 ? <li className="text-xs text-muted-foreground">and {more} more</li> : null}
                </ul>
              ) : (
                "—"
              ),
          },
        ]}
      />
      {image.state === "scanned" ? (
        <Button variant="outline" size="sm" className="justify-self-start" nativeButton={false} render={<a href={imageSbomPath(image.digest)} download />}>
          <IconDownload aria-hidden="true" className="size-3.5" />
          Download SBOM<span className="sr-only"> of {title}</span>
        </Button>
      ) : null}
    </div>
  );
}
