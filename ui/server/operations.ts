import type { Operation } from "@donaldgifford/ui-server/proxy";

// writes are the API's actions, recheck and rescan (DESIGN-0013 § BFF
// changes): the only writes the proxy forwards, and only from the UI's own
// origin.
export const writes: readonly Operation[] = [
  { method: "POST", path: "/api/v1/repositories/{id}/recheck" },
  { method: "POST", path: "/api/v1/repositories/{id}/rescan" },
];

// publicReads are the operations api/openapi.yaml declares with
// `security: []`, proxied without a token.
export const publicReads: readonly string[] = ["/api/v1/status", "/api/v1/openapi.yaml"];
