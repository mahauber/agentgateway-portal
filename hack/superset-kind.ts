import { randomBytes } from "node:crypto";
import { readFile, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { CURRENCY, clientSecret, imageRefs, type Kind, root } from "./kind.ts";

const SUPERSET_IMAGE = imageRefs("superset")[0];
const BUN = imageRefs("bun")[0];

export const SUPERSET = {
  image: SUPERSET_IMAGE.ref.slice(0, SUPERSET_IMAGE.ref.lastIndexOf(`:${SUPERSET_IMAGE.tag}@`)),
  tag: `${SUPERSET_IMAGE.tag}@${SUPERSET_IMAGE.digest}`,
  operatorChart: "oci://ghcr.io/apache/superset-kubernetes-operator/charts/superset-operator",
  operatorVersion: "0.4.0",
  operatorChartDigest: "sha256:0e26dab533e667f376618f12976f4d51951a95a16f6a857ffb3f2412d2ec8a18",
  operatorImageDigest: "sha256:d74ad7abf0c8b06badfe75c946fc9103359833546f2c34effda59000d7b385f3",
  bun: {
    repository: BUN.ref.slice(0, BUN.ref.lastIndexOf(`:${BUN.tag}@`)),
    tag: BUN.tag,
    digest: BUN.digest,
  },
};
const NAMESPACE = "superset";
const OPERATOR_NAMESPACE = "superset-operator-system";
const POSTGRES = "postgres.agp-fixtures.svc.cluster.local:5432";
const DASHBOARD = "focus-costs";

export const SUPERSET_DUMPS: [string, string[]][] = [
  ["superset.yaml", ["get", "supersets,jobs,deployments", "--namespace", NAMESPACE, "--output", "yaml"]],
  [
    "superset.log",
    [
      "logs",
      "--namespace",
      NAMESPACE,
      "--selector",
      "superset.apache.org/parent",
      "--all-containers",
      "--prefix",
      "--tail",
      "-1",
    ],
  ],
  [
    "superset-import.log",
    [
      "logs",
      "--namespace",
      NAMESPACE,
      "--selector",
      "job-name=superset-import",
      "--all-containers",
      "--prefix",
      "--tail",
      "-1",
    ],
  ],
  [
    "superset-operator.log",
    [
      "logs",
      "--namespace",
      OPERATOR_NAMESPACE,
      "--all-containers",
      "--prefix",
      "--tail",
      "-1",
      "deployment/superset-operator",
    ],
  ],
];

async function applyObjects(kind: Kind, name: string, objects: object[]) {
  const file = join(kind.work, name);
  await writeFile(file, objects.map((o) => JSON.stringify(o)).join("\n---\n"));
  await kind.kubectl("apply", "--server-side", "--force-conflicts", "-f", file);
}

async function secretValue(kind: Kind, key: string): Promise<string> {
  const encoded = await kind.kubectl(
    "get",
    "secret",
    "superset",
    "--namespace",
    NAMESPACE,
    "--output",
    `jsonpath={.data.${key}}`,
  );
  return Buffer.from(encoded, "base64").toString("utf8");
}

async function ensureSecret(kind: Kind) {
  const exists = await kind.run("kubectl", [
    "--kubeconfig",
    kind.kubeconfig,
    "get",
    "secret",
    "superset",
    "--namespace",
    NAMESPACE,
  ]);
  if (exists.code === 0) return;
  const random = () => randomBytes(32).toString("base64url");
  await applyObjects(kind, "superset-secret.json", [
    {
      apiVersion: "v1",
      kind: "Secret",
      metadata: { name: "superset", namespace: NAMESPACE },
      stringData: {
        "secret-key": random(),
        "metastore-uri": `postgresql+psycopg2://postgres@${POSTGRES}/superset`,
        "oidc-client-secret": await clientSecret(),
        "importer-password": random(),
        "focus-reader-password": random(),
      },
    },
  ]);
}

export function supersetRedirectURI(supersetURL: string): string {
  return `${supersetURL}/oauth-authorized/oidc`;
}

export async function installSuperset(kind: Kind, issuerURL: string, clientID: string) {
  kind.say(`installing the Superset operator ${SUPERSET.operatorVersion} and Superset ${SUPERSET.tag.split("@")[0]}`);
  await applyObjects(
    kind,
    "superset-namespaces.json",
    [OPERATOR_NAMESPACE, NAMESPACE].map((name) => ({
      apiVersion: "v1",
      kind: "Namespace",
      metadata: {
        name,
        labels: {
          "pod-security.kubernetes.io/enforce": "restricted",
          "pod-security.kubernetes.io/enforce-version": "v1.37",
        },
      },
    })),
  );
  if ((await kind.psql("SELECT 1 FROM pg_database WHERE datname = 'superset'")).length === 0) {
    await kind.psql("CREATE DATABASE superset");
  }
  await kind.helm(
    "upgrade",
    "--install",
    "superset-operator",
    `${SUPERSET.operatorChart}@${SUPERSET.operatorChartDigest}`,
    "--namespace",
    OPERATOR_NAMESPACE,
    "--set-string",
    `image.tag=${SUPERSET.operatorVersion}@${SUPERSET.operatorImageDigest}`,
    "--wait",
    "--timeout",
    "5m",
  );
  await ensureSecret(kind);
  const existed =
    (
      await kind.run("kubectl", [
        "--kubeconfig",
        kind.kubeconfig,
        "get",
        "deployment",
        "superset-web-server",
        "--namespace",
        NAMESPACE,
      ])
    ).code === 0;
  await kind.applyTemplate("test/kind/superset.yaml", {
    SUPERSET_REPOSITORY: SUPERSET.image,
    SUPERSET_TAG: SUPERSET.tag,
    ISSUER_URL: issuerURL,
    CLIENT_ID: clientID,
  });
  await kind.kubectl(
    "wait",
    "--namespace",
    NAMESPACE,
    "--for=jsonpath={.status.phase}=Running",
    "superset/superset",
    "--timeout",
    "900s",
  );
  if (existed) {
    await kind.kubectl(
      "delete",
      "pod",
      "--namespace",
      NAMESPACE,
      "--selector",
      "app.kubernetes.io/instance=superset,app.kubernetes.io/component=web-server",
      "--wait",
    );
  }
  await kind.kubectl(
    "rollout",
    "status",
    "--namespace",
    NAMESPACE,
    "deployment/superset-web-server",
    "--timeout",
    "300s",
  );
}

export async function createReader(kind: Kind) {
  const sql = await readFile(join(root, "superset/focus-reader.sql"), "utf8");
  await kind.must(
    [
      "kubectl",
      "--kubeconfig",
      kind.kubeconfig,
      "exec",
      "--stdin",
      "--namespace",
      "agp-fixtures",
      "deployment/postgres",
      "--",
      "psql",
      "--username",
      "postgres",
      "--set",
      `password=${await secretValue(kind, "focus-reader-password")}`,
      "--set",
      `currency=${CURRENCY}`,
      "--file",
      "-",
    ],
    sql,
  );
}

export async function importAssets(kind: Kind): Promise<string> {
  const bundle = join(kind.work, "superset-assets.zip");
  await kind.must([
    process.execPath,
    "run",
    join(root, "hack/superset-pack.ts"),
    "--database-uri",
    `postgresql+psycopg2://focus_reader@${POSTGRES}/postgres`,
    "--output",
    bundle,
  ]);
  const configMap = await kind.kubectl(
    "create",
    "configmap",
    "superset-import",
    "--namespace",
    NAMESPACE,
    `--from-file=superset-import.ts=${join(root, "hack/superset-import.ts")}`,
    `--from-file=assets.zip=${bundle}`,
    "--dry-run=client",
    "--output=yaml",
  );
  await writeFile(join(kind.work, "superset-import-configmap.yaml"), configMap);
  await kind.kubectl(
    "apply",
    "--server-side",
    "--force-conflicts",
    "-f",
    join(kind.work, "superset-import-configmap.yaml"),
  );
  await kind.kubectl("delete", "job", "superset-import", "--namespace", NAMESPACE, "--ignore-not-found", "--wait");
  await kind.applyTemplate("test/kind/superset-import.yaml", {
    BUN_REPOSITORY: SUPERSET.bun.repository,
    BUN_TAG: SUPERSET.bun.tag,
    BUN_DIGEST: SUPERSET.bun.digest,
  });
  const waited = await kind.run("kubectl", [
    "--kubeconfig",
    kind.kubeconfig,
    "wait",
    "--namespace",
    NAMESPACE,
    "--for=condition=Complete",
    "job/superset-import",
    "--timeout",
    "300s",
  ]);
  const logs = await kind.run("kubectl", [
    "--kubeconfig",
    kind.kubeconfig,
    "logs",
    "--namespace",
    NAMESPACE,
    "job/superset-import",
  ]);
  if (waited.code !== 0) throw new Error(`the import Job did not complete: ${logs.output.trim().slice(0, 500)}`);
  return logs.output.trim();
}

export class Superset {
  cookies = new Map<string, string>();
  constructor(
    readonly base: string,
    readonly issuer: string,
  ) {}

  private keep(response: Response) {
    for (const line of response.headers.getSetCookie()) {
      const [pair] = line.split(";");
      const at = pair.indexOf("=");
      this.cookies.set(pair.slice(0, at), pair.slice(at + 1));
    }
  }

  private cookie(): string {
    return [...this.cookies].map(([k, v]) => `${k}=${v}`).join("; ");
  }

  async signIn(user: string) {
    const login = await fetch(`${this.base}/login/oidc`, { redirect: "manual" });
    this.keep(login);
    const authorize = new URL(login.headers.get("location") ?? "");
    if (login.status !== 302 || !authorize.pathname.endsWith("/authorize")) {
      throw new Error(`/login/oidc answered ${login.status} to ${authorize}`);
    }
    const local = new URL(`${this.issuer}${authorize.pathname}${authorize.search}`);
    local.searchParams.set("login_hint", user);
    const granted = await fetch(local, { redirect: "manual" });
    const callback = granted.headers.get("location");
    if (granted.status !== 302 || !callback) {
      throw new Error(`issuer answered ${granted.status}: ${(await granted.text()).slice(0, 200)}`);
    }
    const done = await fetch(callback, { redirect: "manual", headers: { cookie: this.cookie() } });
    this.keep(done);
    const next = done.headers.get("location") ?? "";
    if (done.status !== 302 || next.includes("/login")) {
      throw new Error(`the callback answered ${done.status} to ${next}`);
    }
  }

  async get(path: string): Promise<{ status: number; text: string }> {
    const response = await fetch(`${this.base}${path}`, { headers: { cookie: this.cookie() } });
    return { status: response.status, text: await response.text() };
  }

  async roles(): Promise<string[]> {
    const res = await this.get("/api/v1/me/roles/");
    if (res.status !== 200) throw new Error(`/api/v1/me/roles/: HTTP ${res.status} ${res.text.slice(0, 200)}`);
    return Object.keys((JSON.parse(res.text) as { result: { roles: Record<string, unknown> } }).result.roles);
  }

  async userRoles(username: string): Promise<string[]> {
    const q = encodeURIComponent(`(filters:!((col:username,opr:eq,value:${username})))`);
    const res = await this.get(`/api/v1/security/users/?q=${q}`);
    if (res.status !== 200) throw new Error(`/api/v1/security/users/: HTTP ${res.status} ${res.text.slice(0, 200)}`);
    const users = (JSON.parse(res.text) as { result: { roles: { name: string }[] }[] }).result;
    if (users.length !== 1) throw new Error(`${users.length} users named ${username}`);
    return users[0].roles.map((r) => r.name);
  }

  async charts(): Promise<{ id: number; slice_name: string }[]> {
    const res = await this.get(`/api/v1/dashboard/${DASHBOARD}/charts`);
    if (res.status !== 200) throw new Error(`dashboard ${DASHBOARD}: HTTP ${res.status} ${res.text.slice(0, 200)}`);
    return (JSON.parse(res.text) as { result: { id: number; slice_name: string }[] }).result;
  }

  async post(path: string, body: unknown): Promise<{ status: number; text: string }> {
    const response = await fetch(`${this.base}${path}`, {
      method: "POST",
      headers: { cookie: this.cookie(), "content-type": "application/json" },
      body: JSON.stringify(body),
    });
    return { status: response.status, text: await response.text() };
  }

  async filters(): Promise<NativeFilter[]> {
    const res = await this.get(`/api/v1/dashboard/${DASHBOARD}`);
    if (res.status !== 200) throw new Error(`dashboard ${DASHBOARD}: HTTP ${res.status} ${res.text.slice(0, 200)}`);
    const metadata = JSON.parse(
      (JSON.parse(res.text) as { result: { json_metadata: string } }).result.json_metadata,
    ) as {
      native_filter_configuration: NativeFilter[];
    };
    return metadata.native_filter_configuration;
  }

  private static data(res: { status: number; text: string }): ChartData {
    if (res.status !== 200) return { status: res.status, rows: [], text: res.text };
    const body = JSON.parse(res.text) as { result: { data: Record<string, unknown>[] }[] };
    return { status: res.status, rows: body.result[0]?.data ?? [], text: res.text };
  }

  async chartData(id: number, filters: QueryFilter[] = []): Promise<ChartData> {
    if (filters.length === 0) return Superset.data(await this.get(`/api/v1/chart/${id}/data/`));
    const chart = await this.get(`/api/v1/chart/${id}`);
    if (chart.status !== 200) return { status: chart.status, rows: [], text: chart.text };
    const context = JSON.parse(
      (JSON.parse(chart.text) as { result: { query_context: string } }).result.query_context,
    ) as {
      queries: { filters: QueryFilter[] }[];
    };
    context.queries[0].filters.push(...filters);
    return Superset.data(await this.post("/api/v1/chart/data", context));
  }

  async filterValues(filter: NativeFilter): Promise<ChartData> {
    const target = filter.targets[0];
    const column = target.column.name;
    return Superset.data(
      await this.post("/api/v1/chart/data", {
        datasource: { id: target.datasetId, type: "table" },
        force: false,
        queries: [{ columns: [column], metrics: [], orderby: [[column, true]], row_limit: 1000 }],
        result_format: "json",
        result_type: "full",
      }),
    );
  }
}

type NativeFilter = { id: string; name: string; targets: { column: { name: string }; datasetId: number }[] };
type QueryFilter = { col: string; op: string; val: unknown };
type ChartData = { status: number; rows: Record<string, unknown>[]; text: string };

type Check = (name: string, body: () => Promise<[boolean, string]>) => Promise<void>;

function asReader(kind: Kind, sql: string) {
  return kind.run("kubectl", [
    "--kubeconfig",
    kind.kubeconfig,
    "exec",
    "--namespace",
    "agp-fixtures",
    "deployment/postgres",
    "--",
    "psql",
    "--username",
    "focus_reader",
    "--dbname",
    "postgres",
    "--no-align",
    "--tuples-only",
    "--field-separator",
    "|",
    "--command",
    sql,
  ]);
}

function rows(output: string): string[][] {
  return output
    .trim()
    .split("\n")
    .filter((line) => line !== "")
    .map((line) => line.split("|"));
}

function sameEntries(a: Record<string, string>, b: Record<string, string>): boolean {
  return Object.keys(a).length === Object.keys(b).length && Object.entries(a).every(([k, v]) => b[k] === v);
}

export async function supersetChecks(
  kind: Kind,
  check: Check,
  superset: () => Superset,
  prefix: string,
  want: { gateway: string; metadata: Record<string, string> },
) {
  await check("focus_reader reads the FOCUS views and usage_monthly and not the journal", async () => {
    const counts = await asReader(
      kind,
      "SELECT (SELECT count(*) FROM focus_v1_5), (SELECT count(*) FROM focus_v1_4), (SELECT count(*) FROM usage_monthly)",
    );
    const views = rows(counts.output);
    const journal = await asReader(kind, "SELECT count(*) FROM journal_event");
    const refused = journal.code !== 0 && journal.output.includes("permission denied");
    return [
      counts.code === 0 && Number(views[0]?.[0]) > 0 && Number(views[0]?.[2]) > 0 && refused,
      `focus_v1_5 ${views[0]?.[0]} rows, focus_v1_4 ${views[0]?.[1]} rows, usage_monthly ${views[0]?.[2]} rows; journal_event: ${journal.output.trim().split("\n")[0]}`,
    ];
  });

  await check("focus_reader reads BillingCurrency as the portal's currency", async () => {
    const out = await asReader(kind, 'SELECT DISTINCT "BillingCurrency" FROM focus_v1_5');
    const found = rows(out.output).map(([c]) => c);
    return [
      out.code === 0 && found.length === 1 && found[0] === CURRENCY,
      `BillingCurrency ${found.join(", ")}, want ${CURRENCY}`,
    ];
  });

  await check("the import Job loads the assets through POST /api/v1/assets/import/", async () => {
    const out = await importAssets(kind);
    return [out.includes('"OK"'), out.slice(0, 200)];
  });

  const admin = superset();
  await check("admin1 signs in to Superset through OIDC and gets Admin from groups", async () => {
    await admin.signIn("admin1");
    const roles = await admin.roles();
    return [roles.includes("Admin"), `roles ${roles.join(", ")}`];
  });

  let charts: { id: number; slice_name: string }[] = [];
  await check("every chart of the dashboard answers its saved query", async () => {
    charts = await admin.charts();
    const answers = await Promise.all(
      charts.map(async (c) => {
        const r = await admin.chartData(c.id);
        return `${c.slice_name}: HTTP ${r.status}, ${r.rows.length} row(s)${r.status === 200 ? "" : ` ${r.text.slice(0, 200)}`}`;
      }),
    );
    return [charts.length === 5 && answers.every((a) => a.includes("HTTP 200")), answers.join("; ")];
  });

  const costPerKey = async (filters: QueryFilter[], where: string): Promise<[boolean, string]> => {
    const chart = charts.find((c) => c.slice_name === "Cost per key");
    if (!chart) return [false, "no chart Cost per key on the dashboard"];
    const data = await admin.chartData(chart.id, filters);
    if (data.status !== 200) return [false, `HTTP ${data.status} ${data.text.slice(0, 200)}`];
    const result = await asReader(
      kind,
      `SELECT "Tags" ->> 'agentgateway/caller', sum("BilledCost"), sum("ConsumedQuantity") FROM focus_v1_5 WHERE "Tags" ->> 'agentgateway/caller_kind' = 'virtual_key'${where} GROUP BY 1`,
    );
    if (result.code !== 0) return [false, result.output.trim()];
    const view = rows(result.output);
    const want = new Map(view.map(([caller, cost, tokens]) => [caller, [Number(cost), Number(tokens)]]));
    const got = new Map(data.rows.map((r) => [String(r.caller), [Number(r.cost), Number(r.tokens)]]));
    const problems: string[] = [];
    for (const [caller, [cost, tokens]] of want) {
      const row = got.get(caller);
      if (!row) problems.push(`${caller} missing`);
      else if (Math.abs(row[0] - cost) > 1e-9 || row[1] !== tokens) {
        problems.push(`${caller}: chart ${row.join("/")}, view ${cost}/${tokens}`);
      }
    }
    for (const caller of got.keys()) if (!want.has(caller)) problems.push(`${caller} not in the view`);
    const ours = [...want.keys()].filter((c) => c.startsWith(prefix));
    return [
      problems.length === 0 && ours.length > 0,
      problems.length > 0
        ? problems.join("; ")
        : `${got.size} keys equal the view; this run: ${ours.map((c) => `${c} ${got.get(c)?.[0]}`).join(", ")}`,
    ];
  };

  await check("chart Cost per key on usage_monthly equals the FOCUS rows of the test data", () => costPerKey([], ""));

  let filters: NativeFilter[] = [];
  const target = (name: string) => filters.find((f) => f.name === name)?.targets[0]?.column.name ?? "";
  const sql = (value: string) => `'${value.replaceAll("'", "''")}'`;
  let metadataValue = "";
  await check("the dashboard's filters Gateway and Key metadata list the gateway and the key metadata", async () => {
    filters = await admin.filters();
    const listed = async (name: string) => {
      const filter = filters.find((f) => f.name === name);
      if (!filter) return [];
      const data = await admin.filterValues(filter);
      if (data.status !== 200) throw new Error(`values of ${name}: HTTP ${data.status} ${data.text.slice(0, 200)}`);
      return data.rows.map((r) => String(r[filter.targets[0].column.name]));
    };
    const gateways = await listed("Gateway");
    const metadata = await listed("Key metadata");
    metadataValue = metadata.find((m) => sameEntries(JSON.parse(m), want.metadata)) ?? "";
    return [
      gateways.includes(want.gateway) && metadataValue !== "" && metadata.includes("{}"),
      `Gateway (${target("Gateway")}): ${gateways.join(", ")}; Key metadata (${target("Key metadata")}): ${metadata.join(", ")}`,
    ];
  });

  await check(`chart Cost per key filtered by the gateway ${want.gateway} equals its FOCUS rows`, () =>
    costPerKey(
      [{ col: target("Gateway"), op: "IN", val: [want.gateway] }],
      ` AND "Tags" ->> 'agentgateway/gateway' = ${sql(want.gateway)}`,
    ),
  );

  await check("chart Cost per key filtered by key metadata equals the FOCUS rows with that metadata", () =>
    costPerKey(
      [{ col: target("Key metadata"), op: "IN", val: [metadataValue] }],
      Object.entries(want.metadata)
        .map(([name, value]) => ` AND "Tags" ->> ${sql(`agentgateway/${name}`)} = ${sql(value)}`)
        .join(""),
    ),
  );

  await check(
    "chart Calls without a price on usage_monthly equals the unpriced FOCUS rows of the test data",
    async () => {
      const chart = charts.find((c) => c.slice_name === "Calls without a price");
      if (!chart) return [false, "no chart Calls without a price on the dashboard"];
      const data = await admin.chartData(chart.id);
      if (data.status !== 200) return [false, `HTTP ${data.status} ${data.text.slice(0, 200)}`];
      const result = await asReader(
        kind,
        `SELECT "Tags" ->> 'agentgateway/caller', "ResourceName", sum("ConsumedQuantity"), sum("BilledCost") FROM focus_v1_5 WHERE "Tags" ->> 'agentgateway/unpriced' = 'true' GROUP BY 1, 2`,
      );
      if (result.code !== 0) return [false, result.output.trim()];
      const want = new Map(
        rows(result.output).map(([caller, model, tokens, cost]) => [
          `${caller} ${model}`,
          `${Number(tokens)}/${Number(cost)}`,
        ]),
      );
      const got = new Map(data.rows.map((r) => [`${r.caller} ${r.model}`, `${Number(r.tokens)}/${Number(r.cost)}`]));
      const problems = [...new Set([...want.keys(), ...got.keys()])]
        .filter((k) => want.get(k) !== got.get(k))
        .map((k) => `${k}: chart ${got.get(k) ?? "none"}, view ${want.get(k) ?? "none"}`);
      const ours = [...want.keys()].filter((k) => k.startsWith(prefix));
      return [
        problems.length === 0 && ours.length > 0,
        problems.length > 0
          ? problems.join("; ")
          : `${got.size} rows equal the view; this run: ${ours.map((k) => `${k} ${got.get(k)}`).join(", ")}`,
      ];
    },
  );

  await check("employee1 signs in to Superset but may not read the charts", async () => {
    const employee = superset();
    await employee.signIn("employee1");
    const roles = await admin.userRoles("employee1");
    const chart = charts[0];
    if (!chart) return [false, "no chart to read"];
    const data = await employee.chartData(chart.id);
    return [
      roles.length === 1 && roles[0] === "Public" && data.status === 403,
      `roles ${roles.join(", ") || "none"}; ${chart.slice_name}: HTTP ${data.status}`,
    ];
  });
}
