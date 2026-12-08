import { EmptyState } from "@donaldgifford/design-system/blocks/empty-state";
import { InlineLoading } from "@donaldgifford/design-system/blocks/inline-state";
import { IconShieldOff } from "@tabler/icons-react";
import type { ReactNode } from "react";

import { type Capability, noCapabilities, useCapabilitiesQuery } from "../api/queries";
import { allows } from "../shell/nav";

// SETTINGS name what turns each capability on, for a stale link's empty
// state (DESIGN-0013 § Capabilities).
export const SETTINGS: Readonly<Record<Capability, { title: string; setting: string }>> = {
  findings: { title: "Findings are off", setting: "security.enabled with store.artifacts" },
  scans: { title: "Scans are off", setting: "security.enabled with a scans block and an App of role scan" },
  imports: { title: "Imports are off", setting: "security.enabled with an import source" },
  effects: { title: "Update effects are off", setting: "security.enabled with effects" },
  images: { title: "Image effects are off", setting: "security.enabled with image effects" },
  policy: { title: "Security policy is off", setting: "a security policy" },
  assessment: { title: "Assessment is off", setting: "assessment" },
  classifier: { title: "No classifier is shown", setting: "assessment with use_public or use_private" },
};

// CapabilityOff is what a page or tab shows when its feature is off.
export function CapabilityOff({ capability }: { capability: Capability }) {
  const { title, setting } = SETTINGS[capability];
  return (
    <EmptyState
      icon={IconShieldOff}
      title={title}
      description={
        <>
          This deployment does not run this feature. It turns on with <span className="font-mono">{setting}</span> in boopd.hcl (docs/config.md).
        </>
      }
    />
  );
}

// RequireCapability renders children when the capability is on (any one
// of a list), a loading line while the capabilities are asked for, and
// CapabilityOff for the first otherwise (a failed ask counts as off).
export function RequireCapability({ capability, children }: { capability: Capability | readonly [Capability, ...Capability[]]; children: ReactNode }) {
  const caps = useCapabilitiesQuery();
  if (caps.isPending) return <InlineLoading />;
  if (!allows(caps.data ?? noCapabilities, capability)) return <CapabilityOff capability={typeof capability === "string" ? capability : capability[0]} />;
  return <>{children}</>;
}
