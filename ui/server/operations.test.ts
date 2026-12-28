import { expect, test } from "bun:test";

import { checkWrites, type OpenApiDocument } from "@donaldgifford/ui-server/testing";

import { publicReads, writes } from "./operations";

const contract = Bun.YAML.parse(await Bun.file(new URL("../../api/openapi.yaml", import.meta.url)).text()) as OpenApiDocument & {
  paths: Record<string, Record<string, { security?: unknown[] }>>;
};

test("the proxy forwards every write in api/openapi.yaml, and nothing else", () => {
  expect(checkWrites(contract, { allowed: writes, refused: [] })).toEqual([]);
});

test("publicReads are the operations api/openapi.yaml leaves unauthenticated", () => {
  const base = contract.servers?.[0]?.url ?? "";
  const open = Object.entries(contract.paths)
    .filter(([, ops]) => Object.values(ops).some((op) => op.security?.length === 0))
    .map(([path]) => `${base}${path}`);
  expect(open.sort()).toEqual([...publicReads].sort());
});
