import { describe, expect, it } from "vitest";
import { focusFileName, focusPath, focusPreviewPath, previewRows } from "./focus";

const ALPHA_TAGS = {
  "agentgateway/cost_center": "CC-1001",
  "agentgateway/caller_kind": "virtual_key",
  "agentgateway/caller": "opencode-team-alpha",
};

const ROWS = [
  {
    ChargePeriodStart: "2026-11-30T00:00:00Z",
    ServiceName: "agentgateway",
    ResourceName: "medium",
    ConsumedQuantity: "1204880",
    ConsumedUnit: "Tokens",
    BilledCost: "1.2049",
    SkuPriceDetails: { TokenDirection: "Input", ModelId: "spark-base" },
    Tags: ALPHA_TAGS,
    CredentialId: null,
  },
  {
    ChargePeriodStart: "2026-11-30T00:00:00Z",
    ServiceName: "agentgateway",
    ResourceName: "medium",
    ConsumedQuantity: "402112",
    ConsumedUnit: "Tokens",
    BilledCost: "0.0402",
    SkuPriceDetails: { x_TokenDirection: "Input", x_TokenCacheAction: "Read" },
    Tags: ALPHA_TAGS,
  },
];

describe("previewRows", () => {
  it("takes the token direction of FOCUS 1.5 and 1.4 and the tags out of their JSON columns", () => {
    expect(previewRows(ROWS)).toEqual([
      {
        chargePeriodStart: "2026-11-30",
        serviceName: "agentgateway",
        resourceName: "medium",
        consumedQuantity: "1204880",
        consumedUnit: "Tokens",
        billedCost: "1.2049",
        tokenDirection: "Input",
        tokenCacheAction: "—",
        tags: "CC-1001 · virtual_key · opencode-team-alpha",
        unpriced: false,
      },
      {
        chargePeriodStart: "2026-11-30",
        serviceName: "agentgateway",
        resourceName: "medium",
        consumedQuantity: "402112",
        consumedUnit: "Tokens",
        billedCost: "0.0402",
        tokenDirection: "Input",
        tokenCacheAction: "Read",
        tags: "CC-1001 · virtual_key · opencode-team-alpha",
        unpriced: false,
      },
    ]);
  });

  it("marks rows with the tag of calls without a price", () => {
    const rows = [{ ...ROWS[0], BilledCost: "0", Tags: { ...ALPHA_TAGS, "agentgateway/unpriced": true } }];
    expect(previewRows(rows)[0]).toMatchObject({ billedCost: "0", unpriced: true });
  });

  it("puts the gateway first in the tags when asked", () => {
    const rows = [{ ...ROWS[0], Tags: { ...ALPHA_TAGS, "agentgateway/gateway": "staging" } }];
    expect(previewRows(rows)[0].tags).toBe("CC-1001 · virtual_key · opencode-team-alpha");
    expect(previewRows(rows, true)[0].tags).toBe("staging · CC-1001 · virtual_key · opencode-team-alpha");
    expect(previewRows([ROWS[0]], true)[0].tags).toBe("— · CC-1001 · virtual_key · opencode-team-alpha");
  });

  it("returns nothing for an empty export", () => {
    expect(previewRows([])).toEqual([]);
  });

  it("shows a dash for missing JSON columns", () => {
    expect(previewRows([{ BilledCost: "0", SkuPriceDetails: null, Tags: "not an object" }])[0]).toMatchObject({
      billedCost: "0",
      tokenDirection: "—",
      tags: "— · — · —",
      unpriced: false,
    });
  });
});

describe("focusPath", () => {
  it("leaves out empty filters", () => {
    const q = {
      from: "2026-11-01",
      to: "2026-11-30",
      format: "parquet" as const,
      caller_kind: "" as const,
      cost_center: " ",
    };
    expect(focusPath(q)).toBe("/api/v1/focus?from=2026-11-01&to=2026-11-30&format=parquet");
    expect(focusPath({ ...q, format: "csv", caller_kind: "virtual_key", cost_center: "CC-1001" })).toBe(
      "/api/v1/focus?from=2026-11-01&to=2026-11-30&format=csv&caller_kind=virtual_key&cost_center=CC-1001",
    );
    expect(focusFileName(q)).toBe("focus-2026-11-01-2026-11-30.parquet");
    expect(focusPreviewPath(q, 4)).toBe("/api/v1/focus/preview?from=2026-11-01&to=2026-11-30&limit=4");
    expect(focusPreviewPath({ ...q, caller_kind: "agent", cost_center: "CC-1" }, 4)).toBe(
      "/api/v1/focus/preview?from=2026-11-01&to=2026-11-30&caller_kind=agent&cost_center=CC-1&limit=4",
    );
    expect(focusPath({ ...q, gateway: "staging" })).toBe(
      "/api/v1/focus?from=2026-11-01&to=2026-11-30&format=parquet&gateway=staging",
    );
    expect(focusPreviewPath({ ...q, gateway: "staging" }, 4)).toBe(
      "/api/v1/focus/preview?from=2026-11-01&to=2026-11-30&gateway=staging&limit=4",
    );
    expect(focusPath({ ...q, metadata: { project: "search relaunch" } })).toBe(
      "/api/v1/focus?from=2026-11-01&to=2026-11-30&format=parquet&metadata.project=search+relaunch",
    );
    expect(focusPreviewPath({ ...q, metadata: { project: "search" } }, 4)).toBe(
      "/api/v1/focus/preview?from=2026-11-01&to=2026-11-30&metadata.project=search&limit=4",
    );
  });
});
