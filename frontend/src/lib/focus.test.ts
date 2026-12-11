import { describe, expect, it } from "vitest";
import { completeLines, focusFileName, focusPath, parseCsv, previewRows } from "./focus";

const CSV = [
  "ChargePeriodStart,ServiceName,ResourceName,ConsumedQuantity,ConsumedUnit,BilledCost,SkuPriceDetails,Tags",
  '2026-11-30T00:00:00Z,agentgateway,medium,1204880,Tokens,1.2049,"{""TokenDirection"":""Input"",""ModelId"":""spark-base""}","{""agentgateway/cost_center"":""CC-1001"",""agentgateway/caller_kind"":""virtual_key"",""agentgateway/caller"":""opencode-team-alpha""}"',
  '2026-11-30T00:00:00Z,agentgateway,medium,402112,Tokens,0.0402,"{""x_TokenDirection"":""Input"",""x_TokenCacheAction"":""Read""}","{""agentgateway/cost_center"":""CC-1001"",""agentgateway/caller_kind"":""virtual_key"",""agentgateway/caller"":""opencode-team-alpha""}"',
  "",
].join("\r\n");

describe("parseCsv", () => {
  it("reads quoted fields with commas and doubled quotes", () => {
    const rows = parseCsv('a,"b,c","say ""hi"""\n1,2,3\n');
    expect(rows).toEqual([
      ["a", "b,c", 'say "hi"'],
      ["1", "2", "3"],
    ]);
  });
});

describe("completeLines", () => {
  it("returns the text up to the wanted number of complete lines", () => {
    expect(completeLines("h\n1\n2\n3", 2)).toBe("h\n1\n");
    expect(completeLines('h\n"a\nb"\n', 2)).toBe('h\n"a\nb"\n');
    expect(completeLines("h\n1", 2)).toBeNull();
  });
});

describe("previewRows", () => {
  it("takes the token direction of FOCUS 1.5 and 1.4 and the tags out of their JSON columns", () => {
    expect(previewRows(parseCsv(CSV))).toEqual([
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
      },
    ]);
  });

  it("returns nothing for an empty export", () => {
    expect(previewRows([])).toEqual([]);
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
  });
});
