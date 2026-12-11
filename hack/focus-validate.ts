import { execFile } from "node:child_process";
import { mkdir, mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { parseArgs } from "node:util";

const VALIDATOR = "focus-validator==2.3.0";
const VALIDATOR_TAG = "v2.3.0";
const FOCUS_VERSION = "1.4";
const CRITERIA = [
  "USAGE_MEASUREMENT_SUPPORTED",
  "UNIT_PRICING_SUPPORTED",
  "TAGGING_SUPPORTED",
  "BILLING_BASED_ON_PROVISIONED_RESOURCES_SUPPORTED",
  "RESOURCE_TYPE_ASSIGNMENT_SUPPORTED",
];
const KNOWN_FAILURES = [
  "CAU-CostAndUsage-D-021-M",
  "CAU-CostAndUsage-D-038-M",
  "CAU-AllocatedMethodDetailsObject-O-000-M",
  "CAU-AllocatedMethodDetailsObject-O-025-M",
  "CAU-CommitmentProgramEligibilityDetailsObject-O-001-M",
  "CAU-ContractAppliedObject-O-067-M",
  "CAU-ConsumedQuantity-C-000-C",
  "CAU-ConsumedQuantity-C-003-C",
  "CAU-ConsumedQuantity-C-005-C",
  "CAU-ConsumedQuantity-C-006-C",
];

const HELP = `Usage: bun run hack/focus-validate.ts <file>...

Validates each FOCUS export (CSV or Parquet) with the FinOps Foundation's ${VALIDATOR} against
FOCUS ${FOCUS_VERSION} and the applicability criteria ${CRITERIA.join(", ")}, run through uvx.
Fails when a rule fails that is not one of the known failures of that validator version, or when a
known failure passes. Prints the failed rules of each file on stdout. Needs uvx and network access
to PyPI and GitHub.`;

type RunResult = { code: number; output: string };

function run(cmd: string, args: string[], cwd: string): Promise<RunResult> {
  return new Promise((done) => {
    execFile(cmd, args, { cwd, maxBuffer: 256 * 1024 * 1024 }, (error, stdout, stderr) => {
      const code = (error as NodeJS.ErrnoException | null)?.code;
      if (code === "ENOENT") return done({ code: 127, output: `${cmd}: not found on PATH` });
      const exit = error ? (typeof code === "number" ? code : ((error as { status?: number }).status ?? 1)) : 0;
      done({ code: exit, output: `${stdout}${stderr}` });
    });
  });
}

function failedRules(report: string): string[] {
  const failed = new Set<string>();
  for (const testcase of report.split("<testcase ").slice(1)) {
    const name = testcase.match(/^name="([A-Za-z0-9-]+) ::/)?.[1];
    if (name && /<(failure|error)\b/.test(testcase)) failed.add(name);
  }
  return [...failed].sort();
}

async function validate(file: string, work: string): Promise<string[]> {
  const report = join(work, "report.xml");
  const result = await run(
    "uvx",
    [
      "--from",
      VALIDATOR,
      "focus-validator",
      "--data-file",
      file,
      "--validate-version",
      FOCUS_VERSION,
      "--focus-dataset",
      "CostAndUsage",
      "--applicability-criteria",
      CRITERIA.join(","),
      "--output-type",
      "unittest",
      "--output-destination",
      report,
    ],
    work,
  );
  if (result.code !== 0) throw new Error(`${VALIDATOR} failed on ${file}:\n${result.output.trim()}`);
  return failedRules(await readFile(report, "utf8"));
}

async function prepare(): Promise<string> {
  const work = await mkdtemp(join(tmpdir(), "focus-validate-"));
  const rules = join(work, "focus_validator", "rules");
  await mkdir(rules, { recursive: true });
  const url = `https://raw.githubusercontent.com/finopsfoundation/focus_validator/${VALIDATOR_TAG}/focus_validator/rules/currency_codes.csv`;
  const res = await fetch(url);
  if (!res.ok) throw new Error(`${url}: ${res.status}`);
  await writeFile(join(rules, "currency_codes.csv"), await res.text());
  return work;
}

const { values, positionals } = parseArgs({
  args: Bun.argv.slice(2),
  options: { help: { type: "boolean", short: "h", default: false } },
  allowPositionals: true,
  strict: true,
});

if (values.help) {
  console.log(HELP);
} else if (positionals.length === 0) {
  console.error(HELP);
  process.exitCode = 2;
} else {
  const work = await prepare();
  try {
    for (const file of positionals.map((p) => resolve(p))) {
      const failed = await validate(file, work);
      const unexpected = failed.filter((id) => !KNOWN_FAILURES.includes(id));
      const fixed = KNOWN_FAILURES.filter((id) => !failed.includes(id));
      console.log(`${file}: ${failed.length} failed rules${failed.length ? `: ${failed.join(", ")}` : ""}`);
      if (unexpected.length) console.error(`${file}: failed rules not known to ${VALIDATOR}: ${unexpected.join(", ")}`);
      if (fixed.length)
        console.error(`${file}: known failures that pass now, update KNOWN_FAILURES: ${fixed.join(", ")}`);
      if (unexpected.length || fixed.length) process.exitCode = 1;
    }
  } finally {
    await rm(work, { recursive: true, force: true });
  }
}
