import { randomBytes } from "node:crypto";
import { join } from "node:path";
import { clientSecret, imageRefs, type Kind, type Portal, parseCSV, root, sleep } from "./kind.ts";

type Check = (name: string, body: () => Promise<[boolean, string]>) => Promise<void>;

type Manifest = { file: string; focus_version: string; bytes: number; sha256: string; created: string };

type Job = {
  spec: { backoffLimit: number };
  status?: { conditions?: { type: string; status: string }[] };
};

const NAMESPACE = "agp-focus-export";
const STORE = "deployment/store";
const PREFIX = "/data/finops/agentgateway/focus-1.5";
const WITHOUT_ROLE = "focus-export-no-role";

export const FOCUS_EXPORT_VALUES = {
  oidc: { bearerAudience: "agentgateway-portal-api", roles: { costReader: { value: "portal-cost-reader" } } },
};

export const FOCUS_EXPORT_DUMPS: [string, string[]][] = [
  ["focus-export.yaml", ["get", "cronjobs,jobs,pods,networkpolicies", "--namespace", NAMESPACE, "--output", "yaml"]],
  [
    "focus-export.log",
    [
      "logs",
      "--namespace",
      NAMESPACE,
      "--selector",
      "app.kubernetes.io/name in (focus-export,store)",
      "--all-containers",
      "--prefix",
      "--tail",
      "-1",
    ],
  ],
];

export type ExportRun = {
  kind: Kind;
  portal: Portal;
  check: Check;
  run: string;
  lateCall: () => Promise<string>;
};

function secret(name: string, data: Record<string, string>) {
  return { apiVersion: "v1", kind: "Secret", metadata: { name, namespace: NAMESPACE }, stringData: data };
}

async function install(kind: Kind) {
  kind.say("installing focus-export/ with rclone serve s3 as the object storage");
  const id = randomBytes(10).toString("hex");
  const key = randomBytes(20).toString("hex");
  await kind.applyTemplate("test/kind/focus-export/store.yaml", { RCLONE_IMAGE: imageRefs("rclone")[0].ref });
  const secrets = {
    apiVersion: "v1",
    kind: "List",
    items: [
      secret("focus-export", { "client-secret": await clientSecret() }),
      secret("store", { "access-key-id": id, "secret-access-key": key, "auth-key": `"${id},${key}"` }),
    ],
  };
  await kind.kubectlIn(JSON.stringify(secrets), "apply", "--server-side", "--force-conflicts", "--filename", "-");
  await kind.kubectl("rollout", "restart", "--namespace", NAMESPACE, STORE);
  await kind.kubectl("rollout", "status", "--namespace", NAMESPACE, STORE, "--timeout", "300s");
  await kind.kubectl(
    "apply",
    "--server-side",
    "--force-conflicts",
    "--kustomize",
    join(root, "test/kind/focus-export"),
  );
}

function inStore(kind: Kind, script: string): Promise<string> {
  return kind.kubectl("exec", "--namespace", NAMESPACE, STORE, "--", "sh", "-c", script);
}

async function stored(kind: Kind): Promise<Map<string, string>> {
  const out = await inStore(kind, `cd ${PREFIX} && find . -type f -exec sha256sum {} +`);
  return new Map(
    out
      .split("\n")
      .filter((line) => line !== "")
      .map((line): [string, string] => [line.slice(66), line.slice(0, 64)])
      .sort(([a], [b]) => a.localeCompare(b)),
  );
}

async function manifests(kind: Kind, months: string[]): Promise<Manifest[]> {
  const out: Manifest[] = [];
  for (const month of months) {
    out.push(JSON.parse(await inStore(kind, `cat ${PREFIX}/billing_period=${month}/manifest.json`)) as Manifest);
  }
  return out;
}

async function start(kind: Kind, name: string, env: Record<string, string> = {}, retries?: number): Promise<Job> {
  let job = await kind.kubectl(
    ...["create", "job", name, "--from=cronjob/focus-export", "--namespace", NAMESPACE],
    ...["--dry-run=client", "--output=json"],
  );
  const pairs = Object.entries(env).map(([k, v]) => `${k}=${v}`);
  if (pairs.length > 0) {
    job = await kind.kubectlIn(
      job,
      ...["set", "env", "--local", "--filename", "-", "--containers", "download", "--output", "json"],
      ...pairs,
    );
  }
  if (retries !== undefined) {
    const changed = JSON.parse(job) as Job;
    changed.spec.backoffLimit = retries;
    job = JSON.stringify(changed);
  }
  await kind.kubectlIn(job, "create", "--filename", "-");
  return finished(kind, name);
}

async function finished(kind: Kind, name: string): Promise<Job> {
  let job: Job | undefined;
  for (let i = 0; i < 300; i++) {
    job = JSON.parse(await kind.kubectl("get", "job", name, "--namespace", NAMESPACE, "--output", "json")) as Job;
    if (outcome(job) !== "running") return job;
    await sleep(1000);
  }
  throw new Error(`the Job ${name} did not finish in 300 s: ${JSON.stringify(job?.status)}`);
}

function outcome(job: Job): "complete" | "failed" | "running" {
  const holds = (type: string) => job.status?.conditions?.some((c) => c.type === type && c.status === "True");
  if (holds("Complete")) return "complete";
  return holds("Failed") ? "failed" : "running";
}

async function log(kind: Kind, job: string): Promise<string> {
  let text = "";
  for (const container of ["download", "upload"]) {
    const args = ["logs", "--namespace", NAMESPACE, "--selector", `job-name=${job}`, "--container", container];
    text += (await kind.run("kubectl", ["--kubeconfig", kind.kubeconfig, ...args, "--tail=-1"])).output;
  }
  return text;
}

function expectedMonths(): [string, string] {
  const yesterday = new Date(Date.now() - 86400_000);
  const before = new Date(Date.UTC(yesterday.getUTCFullYear(), yesterday.getUTCMonth() - 1, 1));
  return [yesterday.toISOString().slice(0, 7), before.toISOString().slice(0, 7)];
}

function rangeOf(month: string): string {
  const [y, m] = month.split("-").map(Number);
  return `from=${month}-01&to=${new Date(Date.UTC(y, m, 0)).toISOString().slice(0, 10)}`;
}

async function summaryRows(portal: Portal, months: string[]): Promise<number[]> {
  const out: number[] = [];
  for (const month of months) {
    const res = await portal.call("GET", `/costs/summary?${rangeOf(month)}`);
    if (res.status !== 200) throw new Error(`GET /costs/summary: HTTP ${res.status} ${res.text}`);
    out.push((JSON.parse(res.text) as { rows: number }).rows);
  }
  return out;
}

async function csvRows(kind: Kind, months: string[]): Promise<number[]> {
  const out: number[] = [];
  for (const month of months) {
    out.push(parseCSV(await inStore(kind, `cat ${PREFIX}/billing_period=${month}/focus.csv`)).length);
  }
  return out;
}

function pathsOf(months: string[], files: string[]): string {
  return months
    .flatMap((month) => files.map((file) => `./billing_period=${month}/${file}`))
    .sort((a, b) => a.localeCompare(b))
    .join(" ");
}

function matches(files: Map<string, string>, months: string[], found: Manifest[], file: string): boolean {
  return months.every((month, i) => {
    const m = found[i];
    return m.file === file && m.focus_version === "1.5" && files.get(`./billing_period=${month}/${file}`) === m.sha256;
  });
}

export async function focusExportChecks(r: ExportRun) {
  const { kind, portal, check, run } = r;
  const months = expectedMonths();
  const job = (name: string) => `focus-export-${run}-${name}`;
  await install(kind);

  await check("the FOCUS export CronJob stores both months as Parquet with matching checksums", async () => {
    const done = await start(kind, job("parquet"));
    if (outcome(done) !== "complete") return [false, `the Job ${outcome(done)}: ${await log(kind, job("parquet"))}`];
    const files = await stored(kind);
    const found = await manifests(kind, months);
    const sizes = (await inStore(kind, `cd ${PREFIX} && wc -c */focus.parquet`)).trim().split("\n").slice(0, 2);
    const bytes = sizes.map((line) => Number(line.trim().split(/\s+/)[0]));
    const magic = await inStore(kind, `cd ${PREFIX} && for f in */focus.parquet; do head -c 4 $f; tail -c 4 $f; done`);
    const ok =
      [...files.keys()].join(" ") === pathsOf(months, ["focus.parquet", "manifest.json"]) &&
      matches(files, months, found, "focus.parquet") &&
      bytes.join(",") === [found[1].bytes, found[0].bytes].join(",") &&
      magic === "PAR1".repeat(4);
    return [ok, `${[...files.keys()].join(" ")}; manifests ${JSON.stringify(found)}; sizes ${bytes.join(",")}`];
  });

  let before = new Map<string, string>();
  let rowsBefore: number[] = [];
  await check("the FOCUS export as CSV has the rows that the cost summary counts", async () => {
    const expected = await summaryRows(portal, months);
    const done = await start(kind, job("csv"), { FORMAT: "csv" });
    if (outcome(done) !== "complete") return [false, `the Job ${outcome(done)}: ${await log(kind, job("csv"))}`];
    before = await stored(kind);
    rowsBefore = await csvRows(kind, months);
    const after = await summaryRows(portal, months);
    const ok =
      matches(before, months, await manifests(kind, months), "focus.csv") &&
      rowsBefore[0] > 0 &&
      rowsBefore.join(",") === expected.join(",") &&
      expected.join(",") === after.join(",");
    return [
      ok,
      `rows of ${months.join(",")}: ${rowsBefore.join(",")}, summary ${expected.join(",")}, afterwards ${after.join(",")}`,
    ];
  });

  await check("a second run replaces the files and brings a late call of the previous month", async () => {
    const month = await r.lateCall();
    const late = months.indexOf(month);
    if (late < 0) return [false, `the late call is of ${month}, not of ${months.join(",")}`];
    const done = await start(kind, job("again"), { FORMAT: "csv" });
    if (outcome(done) !== "complete") return [false, `the Job ${outcome(done)}: ${await log(kind, job("again"))}`];
    const files = await stored(kind);
    const rows = await csvRows(kind, months);
    const expected = await summaryRows(portal, months);
    const changed = `./billing_period=${month}/focus.csv`;
    const ok =
      [...files.keys()].join(" ") === [...before.keys()].join(" ") &&
      files.get(changed) !== before.get(changed) &&
      matches(files, months, await manifests(kind, months), "focus.csv") &&
      rows[late] > rowsBefore[late] &&
      rows.join(",") === expected.join(",");
    return [
      ok,
      `${files.size} files as before; rows of ${month} ${rowsBefore[late]} before the late call, ${rows[late]} after, summary ${expected[late]}`,
    ];
  });

  await check("a token without the cost reader role fails the Job and leaves the files alone", async () => {
    const old = await stored(kind);
    const done = await start(kind, job("no-role"), { CLIENT_ID: WITHOUT_ROLE }, 0);
    const now = await stored(kind);
    const text = await log(kind, job("no-role"));
    const same = JSON.stringify([...old]) === JSON.stringify([...now]);
    return [
      outcome(done) === "failed" && text.includes("403") && old.size > 0 && same,
      `the Job ${outcome(done)}: ${text.split("\n").slice(0, 2).join("; ")}; ${now.size} files unchanged: ${same}`,
    ];
  });

  await check("neither the client secret nor a token is in the export's logs or the storage", async () => {
    const value = await clientSecret();
    const leaks: string[] = [];
    let read = 0;
    const names = ["parquet", "csv", "again", "no-role"];
    for (const name of names) {
      const text = await log(kind, job(name));
      if (text.includes("focus-export: ")) read++;
      if (text.includes(value) || text.includes("eyJ")) leaks.push(`log of ${name}`);
    }
    leaks.push(...(await inStore(kind, `grep -r -l -e '${value}' -e eyJ /data || true`)).split("\n").filter(Boolean));
    return [
      leaks.length === 0 && read === names.length,
      `logs of ${read} Jobs and the storage read; found in ${leaks.join(", ") || "none"}`,
    ];
  });
}
