import { execFile } from "node:child_process";
import { mkdir, mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { parseArgs } from "node:util";

const VALIDATOR = "focus-validator==2.3.0";
const VALIDATOR_TAG = "v2.3.0";
const RULES: Record<string, string> = { "1.4": "1.4", "1.5": "1.4" };
const UNLOADABLE_RULES = ["1.5"];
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

const HELP = `Usage: bun run hack/focus-validate.ts --version <1.4|1.5> <file>...

Validates each FOCUS export (CSV or Parquet) of the given FOCUS version with the FinOps Foundation's
${VALIDATOR} and the applicability criteria ${CRITERIA.join(", ")}, run through uvx. ${VALIDATOR}
cannot load the rules of FOCUS ${UNLOADABLE_RULES.join(", ")}, so an export of version 1.5 is
validated against the rules of FOCUS ${RULES["1.5"]}; the script checks first that those rules still
fail to load. Fails when a rule fails that is not one of the known failures of that validator
version, when a known failure passes, or when the rules of FOCUS ${UNLOADABLE_RULES.join(", ")} load.
Prints the failed rules of each file on stdout. Needs uvx and network access to PyPI and GitHub.`;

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

async function validate(file: string, rules: string, work: string): Promise<string[]> {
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
      rules,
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

async function loads(rules: string, file: string, work: string): Promise<boolean> {
  const result = await run(
    "uvx",
    [
      "--from",
      VALIDATOR,
      "focus-validator",
      "--data-file",
      file,
      "--validate-version",
      rules,
      "--focus-dataset",
      "CostAndUsage",
      "--output-type",
      "unittest",
      "--output-destination",
      join(work, "probe.xml"),
    ],
    work,
  );
  return result.code === 0;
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
  options: {
    help: { type: "boolean", short: "h", default: false },
    version: { type: "string" },
  },
  allowPositionals: true,
  strict: true,
});

const rules = values.version === undefined ? undefined : RULES[values.version];

if (values.help) {
  console.log(HELP);
} else if (positionals.length === 0 || rules === undefined) {
  console.error(HELP);
  process.exitCode = 2;
} else {
  const work = await prepare();
  try {
    const files = positionals.map((p) => resolve(p));
    if (values.version !== rules && (await loads(values.version as string, files[0] as string, work))) {
      console.error(
        `${VALIDATOR} loads the rules of FOCUS ${values.version} now; validate against them and update RULES`,
      );
      process.exitCode = 1;
    }
    for (const file of files) {
      const failed = await validate(file, rules, work);
      const unexpected = failed.filter((id) => !KNOWN_FAILURES.includes(id));
      const fixed = KNOWN_FAILURES.filter((id) => !failed.includes(id));
      console.log(
        `${file} (FOCUS ${values.version}, rules of ${rules}): ${failed.length} failed rules${failed.length ? `: ${failed.join(", ")}` : ""}`,
      );
      if (unexpected.length) console.error(`${file}: failed rules not known to ${VALIDATOR}: ${unexpected.join(", ")}`);
      if (fixed.length)
        console.error(`${file}: known failures that pass now, update KNOWN_FAILURES: ${fixed.join(", ")}`);
      if (unexpected.length || fixed.length) process.exitCode = 1;
    }
  } finally {
    await rm(work, { recursive: true, force: true });
  }
}
