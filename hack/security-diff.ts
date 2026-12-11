import { existsSync } from "node:fs";
import { readFile, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { parseArgs } from "node:util";

const HELP = `Usage: bun run hack/security-diff.ts --current <dir> [--previous <dir>]

Reads trivy-image.json and trivy-fs.json (trivy --format json) and govulncheck.sarif (govulncheck
-format sarif) from the current folder, writes the findings as findings.json beside them, and
compares them with findings.json in the previous folder. Prints a Markdown report of the findings
that are new since then on stdout and exits 1 when there is one. Without a previous findings.json
every finding counts as new.`;

type Finding = {
  key: string;
  source: string;
  id: string;
  target: string;
  severity: string;
  title: string;
  fixed: string;
};

type TrivyReport = {
  Results?: {
    Target: string;
    Vulnerabilities?: {
      VulnerabilityID: string;
      PkgName: string;
      InstalledVersion: string;
      FixedVersion?: string;
      Severity: string;
      Title?: string;
    }[];
    Misconfigurations?: { ID: string; Title: string; Severity: string; Status: string }[];
    Secrets?: { RuleID: string; Title: string; Severity: string; StartLine: number }[];
  }[];
};

type Sarif = {
  runs: {
    tool: { driver: { rules?: { id: string; shortDescription?: { text: string } }[] } };
    results: { ruleId: string; level?: string; message: { text: string } }[];
  }[];
};

async function trivy(file: string, source: string): Promise<Finding[]> {
  const report = JSON.parse(await readFile(file, "utf8")) as TrivyReport;
  const found: Finding[] = [];
  for (const result of report.Results ?? []) {
    const where = result.Target.replace(/ \(.*\)$/, "");
    for (const v of result.Vulnerabilities ?? []) {
      const target = `${where}: ${v.PkgName}@${v.InstalledVersion}`;
      found.push({
        key: `${source}|${v.VulnerabilityID}|${target}`,
        source,
        id: v.VulnerabilityID,
        target,
        severity: v.Severity,
        title: v.Title ?? "",
        fixed: v.FixedVersion ?? "",
      });
    }
    for (const m of result.Misconfigurations ?? []) {
      if (m.Status !== "FAIL") continue;
      found.push({
        key: `${source}|${m.ID}|${result.Target}`,
        source,
        id: m.ID,
        target: result.Target,
        severity: m.Severity,
        title: m.Title,
        fixed: "",
      });
    }
    for (const s of result.Secrets ?? []) {
      found.push({
        key: `${source}|${s.RuleID}|${result.Target}:${s.StartLine}`,
        source,
        id: s.RuleID,
        target: `${result.Target}:${s.StartLine}`,
        severity: s.Severity,
        title: s.Title,
        fixed: "",
      });
    }
  }
  return found;
}

async function govulncheck(file: string): Promise<Finding[]> {
  const sarif = JSON.parse(await readFile(file, "utf8")) as Sarif;
  const found: Finding[] = [];
  for (const run of sarif.runs) {
    const titles = new Map((run.tool.driver.rules ?? []).map((r) => [r.id, r.shortDescription?.text ?? ""]));
    for (const r of run.results) {
      if (r.level !== "error") continue;
      found.push({
        key: `govulncheck|${r.ruleId}|${r.message.text}`,
        source: "govulncheck",
        id: r.ruleId,
        target: r.message.text,
        severity: "called",
        title: titles.get(r.ruleId) ?? "",
        fixed: "",
      });
    }
  }
  return found;
}

function cell(text: string): string {
  return text.replaceAll("|", "\\|").replaceAll("\n", " ");
}

async function main(): Promise<number> {
  const { values } = parseArgs({
    options: {
      current: { type: "string" },
      previous: { type: "string" },
      help: { type: "boolean", short: "h" },
    },
  });
  if (values.help || !values.current) {
    console.error(HELP);
    return values.help ? 0 : 2;
  }

  const current = [
    ...(await trivy(join(values.current, "trivy-image.json"), "trivy image")),
    ...(await trivy(join(values.current, "trivy-fs.json"), "trivy fs")),
    ...(await govulncheck(join(values.current, "govulncheck.sarif"))),
  ];
  await writeFile(join(values.current, "findings.json"), `${JSON.stringify(current, null, 2)}\n`);

  const previousFile = values.previous ? join(values.previous, "findings.json") : "";
  const baseline = previousFile !== "" && existsSync(previousFile);
  const previous = baseline ? (JSON.parse(await readFile(previousFile, "utf8")) as Finding[]) : [];
  const known = new Set(previous.map((f) => f.key));
  const now = new Set(current.map((f) => f.key));
  const added = current.filter((f) => !known.has(f.key));
  const gone = previous.filter((f) => !now.has(f.key)).length;

  const lines = ["## Security scan", ""];
  lines.push(
    baseline
      ? `${current.length} findings, ${added.length} new and ${gone} gone since the previous scan.`
      : `${current.length} findings; no previous scan to compare with, so every finding counts as new.`,
    "",
  );
  if (added.length > 0) {
    lines.push("| Source | ID | Where | Severity | Fixed in | Title |", "|---|---|---|---|---|---|");
    for (const f of added) {
      lines.push(
        `| ${cell(f.source)} | ${cell(f.id)} | ${cell(f.target)} | ${cell(f.severity)} | ${cell(f.fixed)} | ${cell(f.title)} |`,
      );
    }
  }
  console.log(lines.join("\n"));
  return added.length > 0 ? 1 : 0;
}

process.exit(await main());
