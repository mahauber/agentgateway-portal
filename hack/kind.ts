import { type ChildProcess, execFile, execFileSync, spawn } from "node:child_process";
import { createHash, randomBytes } from "node:crypto";
import { mkdir, readFile, rm, writeFile } from "node:fs/promises";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";

export const root = resolve(import.meta.dir, "..");

export function imageRefs(stage: string): { ref: string; tag: string; digest: string }[] {
  const out = execFileSync(join(root, "hack/versions.sh"), ["refs", stage], { encoding: "utf8" });
  return out
    .split("\n")
    .filter((line) => line !== "")
    .map((ref) => {
      const at = ref.lastIndexOf("@");
      const name = ref.slice(0, at);
      return { ref, tag: name.slice(name.lastIndexOf(":") + 1), digest: ref.slice(at + 1) };
    });
}

function agentgatewayVersions(): Record<string, { controller: string; proxy: string }> {
  const proxies = new Map(imageRefs("agentgateway-proxy").map((image) => [image.tag, image.digest]));
  const versions: Record<string, { controller: string; proxy: string }> = {};
  for (const controller of imageRefs("agentgateway-controller")) {
    const proxy = proxies.get(controller.tag);
    if (!proxy) throw new Error(`test/versions: no agentgateway-proxy for controller ${controller.tag}`);
    versions[controller.tag.replace(/^v/, "")] = { controller: controller.digest, proxy };
  }
  return versions;
}

export const VERSIONS = agentgatewayVersions();
export const NEWEST = Object.keys(VERSIONS)[0];
const NODE_IMAGE = imageRefs("kind-node")[0].ref;
const POSTGRES = imageRefs("postgres")[0];
const CHARTS = "oci://cr.agentgateway.dev/charts";
const GATEWAY_API = {
  url: "https://github.com/kubernetes-sigs/gateway-api/releases/download/v1.7.0/standard-install.yaml",
  sha256: "4e2602c4cbe1afbc394d86f4ac6522e1a5263b01133bba1e40a6d1a549e753a1",
};
const NODE_MEMORY = "6g";
const DATABASE_URL = "postgres://postgres@postgres.agp-fixtures.svc.cluster.local:5432/postgres?sslmode=disable";
const REPOSITORY = "mahauber/agentgateway-portal";
const RELEASE_IMAGE = "ghcr.io/mahauber/agentgateway-portal";
const RELEASE_CHART = "ghcr.io/mahauber/charts/agentgateway-portal";
const IDENTITY = `https://github.com/${REPOSITORY}/.github/workflows/release.yml@refs/heads/main`;
const ISSUER = "https://token.actions.githubusercontent.com";
export const CURRENCY = "EUR";
export const IN_CLUSTER_ISSUER = "http://fixtures.agp-fixtures.svc.cluster.local:8080";

export const sleep = (ms: number) => new Promise((done) => setTimeout(done, ms));

type RunResult = { code: number; output: string };

export type PortalSource = { chart: string; sets: string[]; describe: string; image?: string };

export type Client = { redirectURIs: string[]; postLogoutRedirectURIs: string[] };

export function portalClient(portalURL: string): Client {
  return { redirectURIs: [`${portalURL}/auth/callback`], postLogoutRedirectURIs: [`${portalURL}/`] };
}

function since(version: string, release: string | undefined): boolean {
  return !release || Bun.semver.order(release, `${version}-0`) >= 0;
}

export function backendRefGrantMode(release: string | undefined): "route-and-policy" | undefined {
  return since("0.4.0", release) ? "route-and-policy" : undefined;
}

function splitImageRef(image: string): { repository: string; tag: string } {
  const at = image.lastIndexOf(":");
  return { repository: image.slice(0, at), tag: image.slice(at + 1) };
}

export function render(text: string, vars: Record<string, string>): string {
  return text.replace(/\$\{([A-Z_]+)\}/g, (_, name: string) => {
    if (!(name in vars)) throw new Error(`no value for \${${name}}`);
    return vars[name];
  });
}

export function freePort(port = 0): Promise<number> {
  return new Promise((done, fail) => {
    const server = createServer();
    server.once("error", fail);
    server.listen(port, "127.0.0.1", () => {
      const address = server.address();
      server.close(() => done(typeof address === "object" && address ? address.port : 0));
    });
  });
}

export function units(decimal: string): bigint {
  const [whole, fraction = ""] = decimal.trim().split(".");
  return BigInt(whole + fraction.padEnd(18, "0").slice(0, 18));
}

export function parseCSV(text: string): Record<string, string>[] {
  const rows: string[][] = [];
  let row: string[] = [];
  let field = "";
  let quoted = false;
  for (let i = 0; i < text.length; i++) {
    const c = text[i];
    if (quoted) {
      if (c === '"' && text[i + 1] === '"') {
        field += '"';
        i++;
      } else if (c === '"') quoted = false;
      else field += c;
    } else if (c === '"') quoted = true;
    else if (c === ",") {
      row.push(field);
      field = "";
    } else if (c === "\n" || c === "\r") {
      if (c === "\r" && text[i + 1] === "\n") i++;
      row.push(field);
      rows.push(row);
      row = [];
      field = "";
    } else field += c;
  }
  if (field !== "" || row.length > 0) rows.push([...row, field]);
  const [header, ...body] = rows;
  return body.map((r) => Object.fromEntries(header.map((h, i) => [h, r[i] ?? ""])));
}

function varint(value: number | bigint): number[] {
  let n = BigInt(value);
  const out: number[] = [];
  while (n >= 0x80n) {
    out.push(Number(n & 0x7fn) | 0x80);
    n >>= 7n;
  }
  out.push(Number(n));
  return out;
}

function message(field: number, body: ArrayLike<number>): number[] {
  return [...varint((field << 3) | 2), ...varint(body.length), ...Array.from(body)];
}

function attribute(key: string, value: string | number): number[] {
  const any =
    typeof value === "number" ? [...varint(3 << 3), ...varint(value)] : message(1, new TextEncoder().encode(value));
  return message(6, [...message(1, new TextEncoder().encode(key)), ...message(2, any)]);
}

export function otlpRecord(
  at: Date,
  attributes: Record<string, string | number>,
  ids: { trace: Uint8Array; span: Uint8Array } = { trace: randomBytes(16), span: randomBytes(8) },
): number[] {
  const time = new Uint8Array(8);
  new DataView(time.buffer).setBigUint64(0, BigInt(at.getTime()) * 1_000_000n, true);
  return [
    ...varint((1 << 3) | 1),
    ...time,
    ...Object.entries(attributes).flatMap(([key, value]) => attribute(key, value)),
    ...message(9, ids.trace),
    ...message(10, ids.span),
  ];
}

export function otlpBody(records: number[][]): Uint8Array {
  return Uint8Array.from(
    message(
      1,
      message(
        2,
        records.flatMap((record) => message(2, record)),
      ),
    ),
  );
}

export async function settle<T extends readonly unknown[] | []>(
  promises: {
    [K in keyof T]: Promise<T[K]>;
  },
): Promise<T> {
  const results = await Promise.allSettled(promises);
  const failed = results.find((r): r is PromiseRejectedResult => r.status === "rejected");
  if (failed) throw failed.reason;
  return results.map((r) => (r as PromiseFulfilledResult<unknown>).value) as unknown as T;
}

export async function until(
  call: () => Promise<{ status: number; text: string }>,
  done: (status: number) => boolean,
  seconds: number,
): Promise<{ status: number; text: string; ms: number }> {
  const start = Date.now();
  let last = { status: 0, text: "" };
  while (Date.now() - start < seconds * 1000) {
    last = await call();
    if (done(last.status)) return { ...last, ms: Date.now() - start };
    await sleep(250);
  }
  return { ...last, ms: Date.now() - start };
}

export async function chat(
  gateway: string,
  key: string,
  model: string,
  options: { prefix?: string; userAgent?: string } = {},
): Promise<{ status: number; text: string; retryAfter: string | null }> {
  const response = await fetch(`${gateway}${options.prefix ?? ""}/v1/chat/completions`, {
    method: "POST",
    headers: {
      authorization: `Bearer ${key}`,
      "content-type": "application/json",
      "user-agent": options.userAgent ?? "kind-e2e/1",
    },
    body: JSON.stringify({ model, messages: [{ role: "user", content: "hello" }] }),
  });
  return { status: response.status, text: await response.text(), retryAfter: response.headers.get("retry-after") };
}

export class Portal {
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
    const login = await fetch(`${this.base}/auth/login`, { redirect: "manual" });
    this.keep(login);
    const authorize = new URL(login.headers.get("location") ?? "");
    const local = new URL(`${this.issuer}${authorize.pathname}${authorize.search}`);
    local.searchParams.set("login_hint", user);
    const granted = await fetch(local, { redirect: "manual" });
    const callback = granted.headers.get("location");
    if (granted.status !== 302 || !callback) throw new Error(`issuer answered ${granted.status}`);
    const done = await fetch(callback, { redirect: "manual", headers: { cookie: this.cookie() } });
    this.keep(done);
    if (done.status !== 302 || !this.cookies.get("agp_session")) {
      throw new Error(`callback answered ${done.status}: ${await done.text()}`);
    }
  }

  async call(
    method: string,
    path: string,
    body?: unknown,
    headers: Record<string, string> = {},
  ): Promise<{ status: number; text: string }> {
    const response = await fetch(`${this.base}/api/v1${path}`, {
      method,
      headers: {
        cookie: this.cookie(),
        origin: this.base,
        "x-portal-request": "1",
        "content-type": "application/json",
        ...headers,
      },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    return { status: response.status, text: await response.text() };
  }

  async createKey(key: {
    name: string;
    purpose: string;
    cost_center: string;
    models: string[];
    monthly_budget: string;
    days: number;
    budget_mode?: "hard" | "soft" | "throttle";
    throttle_requests_per_minute?: number;
    owner?: { kind: "person" | "group" | "subject"; email?: string; group?: string; subject?: string; name?: string };
    metadata?: Record<string, string>;
    alerts?: { channel: string };
    rotation_interval_days?: number;
  }): Promise<string> {
    const { days, ...body } = key;
    const expires = new Date(Date.now() + days * 86400_000).toISOString().slice(0, 10);
    const res = await this.call("POST", "/keys", { ...body, expires });
    if (res.status !== 201) throw new Error(`POST /keys ${key.name}: ${res.status} ${res.text}`);
    return (JSON.parse(res.text) as { secret: string }).secret;
  }
}

export class Kind {
  readonly work: string;
  readonly kubeconfig: string;
  private readonly env: NodeJS.ProcessEnv;
  private readonly forwards = new Map<number, ChildProcess>();

  constructor(
    readonly cluster: string,
    readonly tag: string,
    readonly release?: string,
  ) {
    this.work = join(tmpdir(), `agp-kind-${cluster}`);
    this.kubeconfig = join(this.work, "kubeconfig");
    this.env = { ...process.env, KUBECONFIG: this.kubeconfig };
  }

  say(line: string) {
    console.error(`[${this.tag}] ${line}`);
  }

  run(cmd: string, args: string[], input?: string): Promise<RunResult> {
    return new Promise((done) => {
      const child = execFile(
        cmd,
        args,
        { env: this.env, cwd: root, maxBuffer: 256 * 1024 * 1024 },
        (error, stdout, stderr) => {
          const code = (error as NodeJS.ErrnoException | null)?.code;
          if (code === "ENOENT") return done({ code: 127, output: `${cmd}: not found on PATH` });
          const exit = error ? (typeof code === "number" ? code : ((error as { status?: number }).status ?? 1)) : 0;
          done({ code: exit, output: error ? `${stdout}${stderr}` : stdout });
        },
      );
      if (input !== undefined) child.stdin?.end(input);
    });
  }

  async must(args: string[], input?: string): Promise<string> {
    const result = await this.run(args[0], args.slice(1), input);
    if (result.code !== 0) throw new Error(`${args.join(" ")} failed:\n${result.output.trim()}`);
    return result.output;
  }

  kubectl(...args: string[]): Promise<string> {
    return this.must(["kubectl", "--kubeconfig", this.kubeconfig, ...args]);
  }

  kubectlIn(input: string, ...args: string[]): Promise<string> {
    return this.must(["kubectl", "--kubeconfig", this.kubeconfig, ...args], input);
  }

  helm(...args: string[]): Promise<string> {
    return this.must(["helm", "--kubeconfig", this.kubeconfig, ...args]);
  }

  async exists(): Promise<boolean> {
    const clusters = (await this.must(["kind", "get", "clusters"])).split("\n").map((line) => line.trim());
    return clusters.includes(this.cluster);
  }

  async up(config: string): Promise<boolean> {
    await mkdir(this.work, { recursive: true });
    const created = !(await this.exists());
    if (created) {
      this.say(`creating the kind cluster ${this.cluster}`);
      const file = join(this.work, "cluster.yaml");
      await writeFile(file, render(config, { NODE_IMAGE }));
      await this.must([
        "kind",
        "create",
        "cluster",
        "--name",
        this.cluster,
        "--config",
        file,
        "--kubeconfig",
        this.kubeconfig,
        "--wait",
        "180s",
      ]);
    } else {
      this.say(`reusing the kind cluster ${this.cluster}`);
      await this.must(["kind", "export", "kubeconfig", "--name", this.cluster, "--kubeconfig", this.kubeconfig]);
    }
    await this.must([
      "docker",
      "update",
      "--memory",
      NODE_MEMORY,
      "--memory-swap",
      NODE_MEMORY,
      `${this.cluster}-control-plane`,
    ]);
    return created;
  }

  async down() {
    this.say(`deleting the kind cluster ${this.cluster}`);
    await this.run("kind", ["delete", "cluster", "--name", this.cluster, "--kubeconfig", this.kubeconfig]);
    await rm(this.work, { recursive: true, force: true });
  }

  stopForwards() {
    for (const child of this.forwards.values()) child.kill();
  }

  async buildImage(name: string, dockerfile: string): Promise<string> {
    const id = (
      await this.must(["docker", "build", "--quiet", "--file", dockerfile, "--tag", `${name}:${this.cluster}`, "."])
    ).trim();
    const tag = `kind-${id.replace(/^sha256:/, "").slice(0, 12)}`;
    await this.must(["docker", "tag", id, `${name}:${tag}`]);
    return `${name}:${tag}`;
  }

  async load(image: string) {
    await this.must(["kind", "load", "docker-image", image, "--name", this.cluster]);
  }

  async portalSource(): Promise<PortalSource> {
    const release = this.release;
    if (!release) {
      const image = await this.buildImage("agentgateway-portal", "Dockerfile");
      const [repository, tag] = image.split(":");
      return {
        chart: join(root, "charts/agentgateway-portal"),
        sets: [`image.repository=${repository}`, `image.tag=${tag}`, `currency=${CURRENCY}`],
        describe: `the working tree (${image})`,
        image,
      };
    }
    const { chart, image } = await this.verifyRelease(release);
    return {
      chart: `oci://${chart}`,
      sets: [
        `image.repository=${RELEASE_IMAGE}`,
        `image.tag=${release}`,
        `image.digest=${image.split("@")[1]}`,
        ...(since("0.4.0", release) ? [`currency=${CURRENCY}`] : []),
      ],
      describe: `release ${release} (${image}, chart ${chart})`,
    };
  }

  async verifyRelease(version: string): Promise<{ chart: string; image: string }> {
    if (!/^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$/.test(version)) throw new Error(`not a release version: ${version}`);
    const dir = join(this.work, `release-${version}`);
    await mkdir(dir, { recursive: true });
    this.say(`downloading the digests and checksums of release v${version}`);
    const assets = ["SHA256SUMS", "SHA256SUMS.sigstore.json", "image-digest.txt", "chart-digest.txt"];
    for (const asset of assets) {
      const url = `https://github.com/${REPOSITORY}/releases/download/v${version}/${asset}`;
      const response = await fetch(url);
      if (!response.ok) throw new Error(`${url}: ${response.status}`);
      await writeFile(join(dir, asset), Buffer.from(await response.arrayBuffer()));
    }
    const signer = ["--certificate-identity", IDENTITY, "--certificate-oidc-issuer", ISSUER];
    this.say("verifying SHA256SUMS with cosign");
    await this.must([
      "cosign",
      "verify-blob",
      "--bundle",
      join(dir, "SHA256SUMS.sigstore.json"),
      ...signer,
      join(dir, "SHA256SUMS"),
    ]);
    const sums = new Map(
      (await readFile(join(dir, "SHA256SUMS"), "utf8"))
        .split("\n")
        .filter((line) => line.trim() !== "")
        .map((line) => {
          const [sum, name] = line.trim().split(/\s+\*?/);
          return [name, sum] as const;
        }),
    );
    const refs: Record<string, string> = {};
    for (const [asset, repository] of [
      ["image-digest.txt", RELEASE_IMAGE],
      ["chart-digest.txt", RELEASE_CHART],
    ]) {
      const body = await readFile(join(dir, asset));
      const sum = createHash("sha256").update(body).digest("hex");
      if (sums.get(asset) !== sum) throw new Error(`${asset}: sha256 ${sum}, SHA256SUMS says ${sums.get(asset)}`);
      const ref = body.toString("utf8").trim();
      if (!new RegExp(`^${repository.replaceAll(".", "\\.")}@sha256:[0-9a-f]{64}$`).test(ref)) {
        throw new Error(`${asset}: ${ref} is not ${repository}@sha256:<digest>`);
      }
      this.say(`verifying ${ref} with cosign`);
      await this.must(["cosign", "verify", ...signer, ref]);
      refs[asset] = ref;
    }
    const chart = refs["chart-digest.txt"];
    const meta = await this.helm("show", "chart", `oci://${chart}`);
    const shown = meta.match(/^version:\s*"?([^"\s]+)"?\s*$/m)?.[1];
    if (shown !== version) throw new Error(`${chart} is chart version ${shown}, not ${version}`);
    return { chart, image: refs["image-digest.txt"] };
  }

  private async gatewayAPI() {
    const response = await fetch(GATEWAY_API.url);
    if (!response.ok) throw new Error(`${GATEWAY_API.url}: ${response.status}`);
    const body = Buffer.from(await response.arrayBuffer());
    const sum = createHash("sha256").update(body).digest("hex");
    if (sum !== GATEWAY_API.sha256)
      throw new Error(`${GATEWAY_API.url}: sha256 ${sum}, expected ${GATEWAY_API.sha256}`);
    const file = join(this.work, "gateway-api.yaml");
    await writeFile(file, body);
    await this.kubectl("apply", "--server-side", "--force-conflicts", "-f", file);
  }

  async applyTemplate(path: string, vars: Record<string, string>) {
    const file = join(this.work, path.split("/").at(-1) ?? "manifest.yaml");
    await writeFile(file, render(await readFile(join(root, path), "utf8"), vars));
    await this.kubectl("apply", "--server-side", "--force-conflicts", "-f", file);
  }

  async installCRDs(version: string) {
    this.say("installing the Gateway API CRDs and agentgateway's CRDs");
    await this.gatewayAPI();
    await this.helm(
      "upgrade",
      "--install",
      "agentgateway-crds",
      `${CHARTS}/agentgateway-crds`,
      "--version",
      `v${version}`,
      "--namespace",
      "agentgateway-system",
      "--create-namespace",
      "--wait",
    );
  }

  async installController(version: string) {
    const grantMode = backendRefGrantMode(this.release);
    this.say(
      `installing the agentgateway controller ${version} with AGW_BACKEND_REF_GRANT_MODE ${grantMode ?? "at its default"}`,
    );
    await this.helm(
      "upgrade",
      "--install",
      "agentgateway",
      `${CHARTS}/agentgateway`,
      "--version",
      `v${version}`,
      "--namespace",
      "agentgateway-system",
      "--set-string",
      `controller.image.tag=v${version}@${VERSIONS[version].controller}`,
      "--set-string",
      "podSecurityContext.seccompProfile.type=RuntimeDefault",
      "--set-string",
      "resources.limits.memory=512Mi",
      ...(grantMode ? ["--set-string", `controller.extraEnv.AGW_BACKEND_REF_GRANT_MODE=${grantMode}`] : []),
      "--wait",
      "--timeout",
      "5m",
    );
  }

  async waitForGateway(namespace: string) {
    await this.kubectl(
      "wait",
      "--namespace",
      namespace,
      "--for=condition=Programmed",
      "gateway/agentgateway",
      "--timeout",
      "300s",
    );
    await this.kubectl("rollout", "status", "--namespace", namespace, "deployment/agentgateway", "--timeout", "300s");
  }

  async installStack(
    version: string,
    fixturesImage: string,
    issuerURL: string,
    client: Client,
    extra?: { path: string; vars: Record<string, string> },
  ) {
    const digests = VERSIONS[version];
    const fixtures = splitImageRef(fixturesImage);
    await this.installCRDs(version);

    this.say("applying the namespaces, Postgres, Valkey, the rate limit service, the fixtures and the Gateway");
    await this.applyTemplate("test/kind/stack.yaml", {
      FIXTURES_REPOSITORY: fixtures.repository,
      FIXTURES_TAG: fixtures.tag,
      ISSUER_URL: issuerURL,
      REDIRECT_URIS: client.redirectURIs.join(","),
      POST_LOGOUT_REDIRECT_URIS: client.postLogoutRedirectURIs.join(","),
      PROXY_TAG: `v${version}`,
      PROXY_DIGEST: digests.proxy,
      POSTGRES_TAG: POSTGRES.tag,
      POSTGRES_DIGEST: POSTGRES.digest,
    });
    if (extra) {
      this.say(`applying ${extra.path}`);
      await this.applyTemplate(extra.path, extra.vars);
    }

    await this.installController(version);

    for (const [namespace, name] of [
      ["agp-fixtures", "postgres"],
      ["agp-fixtures", "fixtures"],
      ["agp-ratelimit", "valkey"],
      ["agp-ratelimit", "ratelimit"],
    ]) {
      await this.kubectl("rollout", "status", "--namespace", namespace, `deployment/${name}`, "--timeout", "300s");
    }
    await this.waitForGateway("ai-gateway");
  }

  async installRemoteGateway(
    version: string,
    fixturesImage: string,
    vars: Record<string, string>,
    agentgateway: boolean,
    more?: { path: string; vars: Record<string, string> },
  ) {
    const namespace = vars.NAMESPACE;
    const fixtures = splitImageRef(fixturesImage);
    if (agentgateway) await this.installCRDs(version);
    this.say(`applying the gateway ${vars.GATEWAY} in ${namespace}`);
    await this.applyTemplate("test/kind/remote.yaml", {
      ...vars,
      FIXTURES_REPOSITORY: fixtures.repository,
      FIXTURES_TAG: fixtures.tag,
      PROXY_TAG: `v${version}`,
      PROXY_DIGEST: VERSIONS[version].proxy,
    });
    if (more) await this.applyTemplate(more.path, more.vars);
    if (agentgateway) await this.installController(version);
    await this.kubectl("rollout", "status", "--namespace", namespace, "deployment/stub", "--timeout", "300s");
    await this.waitForGateway(namespace);
  }

  async nodeIP(): Promise<string> {
    return (
      await this.must([
        "docker",
        "inspect",
        "--format",
        "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}",
        `${this.cluster}-control-plane`,
      ])
    ).trim();
  }

  async installPortal(
    source: PortalSource,
    publicURL: string,
    issuerURL: string,
    sets: string[] = [],
    extraValues?: (apiServerCIDRs: string[]) => string,
  ) {
    this.say(`installing the portal from ${source.describe}`);
    await writeFile(join(this.work, "database-url"), DATABASE_URL);
    await writeFile(join(this.work, "client-secret"), await clientSecret());
    for (const [name, key, file] of [
      ["portal-database", "url", "database-url"],
      ["portal-oidc", "client-secret", "client-secret"],
    ]) {
      const manifest = await this.kubectl(
        "create",
        "secret",
        "generic",
        name,
        "--namespace",
        "agentgateway-portal",
        `--from-file=${key}=${join(this.work, file)}`,
        "--dry-run=client",
        "--output=yaml",
      );
      await writeFile(join(this.work, `${name}.yaml`), manifest);
      await this.kubectl("apply", "--server-side", "--force-conflicts", "-f", join(this.work, `${name}.yaml`));
    }

    const slices = JSON.parse(
      await this.kubectl(
        "get",
        "endpointslices",
        "--namespace",
        "default",
        "--selector",
        "kubernetes.io/service-name=kubernetes",
        "--output",
        "json",
      ),
    ) as { items: { endpoints: { addresses: string[] }[] }[] };
    const cidrs = slices.items.flatMap((s) => s.endpoints.flatMap((e) => e.addresses.map((a) => `${a}/32`)));
    const values = join(this.work, "portal-values.yaml");
    await writeFile(
      values,
      render(await readFile(join(root, "test/kind/portal-values.yaml"), "utf8"), {
        PUBLIC_URL: publicURL,
        ISSUER_URL: issuerURL,
        API_SERVER_CIDRS: JSON.stringify(cidrs),
      }),
    );
    const more: string[] = [];
    if (source.image) more.push("--values", join(root, "test/kind/budget-values.yaml"));
    if (extraValues) {
      const file = join(this.work, "portal-values-more.yaml");
      await writeFile(file, extraValues(cidrs));
      more.push("--values", file);
    }
    await this.helm(
      "upgrade",
      "--install",
      "agentgateway-portal",
      source.chart,
      "--namespace",
      "agentgateway-portal",
      "--values",
      values,
      ...more,
      ...[...source.sets, ...sets].flatMap((set) => ["--set-string", set]),
      "--wait",
      "--timeout",
      "5m",
    );
  }

  forward(namespace: string, service: string, port: number, local: number): Promise<string> {
    return this.forwardTo(namespace, `service/${service}`, port, local);
  }

  async forwardTo(namespace: string, target: string, port: number, local: number): Promise<string> {
    const previous = this.forwards.get(local);
    if (previous && previous.exitCode === null && previous.signalCode === null) {
      const gone = new Promise((done) => previous.once("exit", done));
      previous.kill();
      await gone;
    }
    const child = spawn(
      "kubectl",
      [
        "--kubeconfig",
        this.kubeconfig,
        "port-forward",
        "--namespace",
        namespace,
        "--address",
        "127.0.0.1",
        target,
        `${local}:${port}`,
      ],
      { env: this.env, stdio: "ignore" },
    );
    this.forwards.set(local, child);
    const base = `http://127.0.0.1:${local}`;
    for (let i = 0; i < 60; i++) {
      try {
        await fetch(base, { signal: AbortSignal.timeout(1000) });
        return base;
      } catch {
        await sleep(500);
      }
    }
    throw new Error(`port-forward to ${namespace}/${target}:${port} did not answer on ${base}`);
  }

  async psql(sql: string): Promise<string[][]> {
    const out = await this.kubectl(
      "exec",
      "--namespace",
      "agp-fixtures",
      "deployment/postgres",
      "--",
      "psql",
      "--username",
      "postgres",
      "--no-align",
      "--tuples-only",
      "--field-separator",
      "|",
      "--command",
      sql,
    );
    return out
      .trim()
      .split("\n")
      .filter((line) => line !== "")
      .map((line) => line.split("|"));
  }

  async collectLogs(logs: string, more: [string, string[]][] = []) {
    await rm(logs, { recursive: true, force: true });
    await mkdir(logs, { recursive: true });
    const dumps: [string, string[]][] = [
      ["pods.txt", ["get", "pods", "--all-namespaces", "--output", "wide"]],
      ["events.txt", ["get", "events", "--all-namespaces", "--sort-by", ".lastTimestamp"]],
      [
        "agentgateway.yaml",
        ["get", "gateways,agentgatewaypolicies,agentgatewaymodels", "--all-namespaces", "--output", "yaml"],
      ],
      ["secrets.txt", ["get", "secrets,configmaps", "--namespace", "ai-gateway", "--show-labels"]],
    ];
    const selectors: [string, string, string][] = [
      ["portal", "agentgateway-portal", "app.kubernetes.io/name=agentgateway-portal"],
      ["proxy", "ai-gateway", "gateway.networking.k8s.io/gateway-name=agentgateway"],
      ["ratelimit", "agp-ratelimit", "app.kubernetes.io/name=ratelimit"],
      ["fixtures", "agp-fixtures", "app.kubernetes.io/name=fixtures"],
      ["postgres", "agp-fixtures", "app.kubernetes.io/name=postgres"],
      ["controller", "agentgateway-system", "app.kubernetes.io/name=agentgateway"],
    ];
    for (const [file, namespace, selector] of selectors) {
      dumps.push([
        `${file}.log`,
        ["logs", "--namespace", namespace, "--selector", selector, "--all-containers", "--prefix", "--tail", "-1"],
      ]);
    }
    for (const [file, args] of [...dumps, ...more]) {
      const result = await this.run("kubectl", ["--kubeconfig", this.kubeconfig, ...args]);
      await writeFile(join(logs, file), result.output);
    }
    this.say(`wrote the cluster's state and logs to ${logs}`);
  }
}

export async function clientSecret(): Promise<string> {
  const source = await readFile(join(root, "internal/oidctest/oidctest.go"), "utf8");
  const value = source.match(/ClientSecret\s*=\s*"([^"]+)"/)?.[1];
  if (!value) throw new Error("internal/oidctest/oidctest.go: no ClientSecret");
  return value;
}
