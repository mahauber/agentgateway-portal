import { type ChildProcess, execFile, spawn } from "node:child_process";
import { createHash, randomBytes } from "node:crypto";
import { parseArgs } from "node:util";

const HELP = `Usage: bun run hack/otlp-token.ts issue --gateway <name> --sender-namespace <namespace> [options]
       bun run hack/otlp-token.ts retire --gateway <name> --token <id> --sender-namespace <namespace> [--confirm] [options]

Issues and retires the bearer tokens with which a gateway sends its access log to the portal's
OTLP intake (docs/gateway.md, "Sender credentials"). The portal holds only their SHA-256 hashes,
in the Secret --portal-secret, one key per gateway, one hash per line; the gateway reads its token
from the key Authorization of the Secret --sender-secret in --sender-namespace, which its
AgentgatewayPolicy names in backend.auth.secretRef.

issue generates a new token, adds its hash to the portal's Secret beside the ones there, waits
until every running portal pod that checks credentials has loaded it (read from its metrics
through a port-forward, at most --wait seconds), and only then writes the token into the sender's
Secret, so that no export request meets a portal that does not know it yet. Running it again is
the rotation: the old token keeps working until it is retired. It prints the new token's id, the
first twelve hex characters of its hash, on stdout; the token itself is never printed.

retire removes the hash of the token --token from the portal's Secret. It refuses while the
sender's Secret still holds that token, while any portal pod has accepted it in the last --idle
seconds, and to remove a gateway's last hash. Without --confirm it only says what it would remove.

Options:
  --gateway <name>             the gateway, a key of the portal's Secret (default for gateway)
  --portal-namespace <ns>      the portal's release namespace (default agentgateway-portal)
  --portal-secret <name>       journal.intake.auth.tokenHashesSecret (default agentgateway-portal-otlp-tokens)
  --portal-selector <labels>   label selector of the portal's pods (default app.kubernetes.io/name=agentgateway-portal)
  --portal-kubeconfig <file>   kubeconfig of the portal's cluster (default kubectl's)
  --portal-context <context>   its context (default the current one)
  --sender-namespace <ns>      namespace of the gateway's AgentgatewayPolicy
  --sender-secret <name>       the Secret it names (default agentgateway-portal-otlp-token)
  --sender-kubeconfig <file>   kubeconfig of the gateway's cluster (default --portal-kubeconfig)
  --sender-context <context>   its context (default --portal-context)
  --metrics-port <port>        the portal's metrics port (default 9090)
  --wait <seconds>             how long issue waits for the portal pods (default 300)
  --token <id>                 the token to retire, as issue printed it (retire)
  --idle <seconds>             how long the token must have gone unused (retire, default 300)
  --dry-run                    issue: say what would change and change nothing
  --confirm                    retire: remove the hash`;

type Cluster = { kubeconfig?: string; context?: string };
type Secret = { data: Record<string, string>; resourceVersion?: string };
type PodMetrics = { pod: string; checked: boolean; lastUsed: Map<string, number> };

const say = (line: string) => console.error(line);
const sleep = (ms: number) => new Promise((done) => setTimeout(done, ms));

function kubectlArgs(cluster: Cluster, args: string[]): string[] {
  const out: string[] = [];
  if (cluster.kubeconfig) out.push("--kubeconfig", cluster.kubeconfig);
  if (cluster.context) out.push("--context", cluster.context);
  return [...out, ...args];
}

function run(cluster: Cluster, args: string[], input?: string): Promise<{ code: number; output: string }> {
  return new Promise((done) => {
    const child = execFile(
      "kubectl",
      kubectlArgs(cluster, args),
      { maxBuffer: 64 * 1024 * 1024 },
      (error, stdout, stderr) => {
        const code = (error as NodeJS.ErrnoException | null)?.code;
        if (code === "ENOENT") return done({ code: 127, output: "kubectl: not found on PATH" });
        done({ code: error ? 1 : 0, output: error ? `${stdout}${stderr}` : stdout });
      },
    );
    if (input !== undefined) child.stdin?.end(input);
  });
}

async function must(cluster: Cluster, args: string[], input?: string): Promise<string> {
  const result = await run(cluster, args, input);
  if (result.code !== 0) throw new Error(`kubectl ${args.join(" ")} failed:\n${result.output.trim()}`);
  return result.output;
}

async function readSecret(cluster: Cluster, namespace: string, name: string): Promise<Secret | undefined> {
  const out = await must(cluster, [
    "get",
    "secret",
    name,
    "--namespace",
    namespace,
    "--output",
    "json",
    "--ignore-not-found",
  ]);
  if (out.trim() === "") return undefined;
  const s = JSON.parse(out) as { data?: Record<string, string>; metadata: { resourceVersion: string } };
  const data: Record<string, string> = {};
  for (const [k, v] of Object.entries(s.data ?? {})) data[k] = Buffer.from(v, "base64").toString("utf8");
  return { data, resourceVersion: s.metadata.resourceVersion };
}

async function writeSecret(
  cluster: Cluster,
  namespace: string,
  name: string,
  data: Record<string, string>,
  current?: Secret,
) {
  const encoded: Record<string, string> = {};
  for (const [k, v] of Object.entries(data)) encoded[k] = Buffer.from(v, "utf8").toString("base64");
  const manifest = {
    apiVersion: "v1",
    kind: "Secret",
    type: "Opaque",
    metadata: { name, namespace, ...(current?.resourceVersion ? { resourceVersion: current.resourceVersion } : {}) },
    data: encoded,
  };
  await must(cluster, [current ? "replace" : "create", "--filename", "-"], JSON.stringify(manifest));
}

function hashLines(text: string | undefined): string[] {
  return (text ?? "")
    .split("\n")
    .map((line) => line.trim())
    .filter((line) => line !== "");
}

async function runningPods(cluster: Cluster, namespace: string, selector: string): Promise<string[]> {
  const out = await must(cluster, [
    "get",
    "pods",
    "--namespace",
    namespace,
    "--selector",
    selector,
    "--output",
    "json",
  ]);
  const list = JSON.parse(out) as { items: { metadata: { name: string }; status: { phase: string } }[] };
  return list.items.filter((p) => p.status.phase === "Running").map((p) => p.metadata.name);
}

function forward(
  cluster: Cluster,
  namespace: string,
  pod: string,
  port: number,
): Promise<{ child: ChildProcess; local: number }> {
  return new Promise((done, fail) => {
    const child = spawn(
      "kubectl",
      kubectlArgs(cluster, ["port-forward", "--namespace", namespace, `pod/${pod}`, `:${port}`]),
      {
        stdio: ["ignore", "pipe", "pipe"],
      },
    );
    let seen = "";
    const timer = setTimeout(() => {
      child.kill();
      fail(new Error(`port-forward to ${namespace}/${pod}:${port} did not start: ${seen.trim()}`));
    }, 15_000);
    const read = (chunk: Buffer) => {
      seen += chunk.toString();
      const match = /Forwarding from 127\.0\.0\.1:(\d+)/.exec(seen);
      if (match) {
        clearTimeout(timer);
        done({ child, local: Number(match[1]) });
      }
    };
    child.stdout.on("data", read);
    child.stderr.on("data", read);
    child.on("exit", () => {
      clearTimeout(timer);
      fail(new Error(`port-forward to ${namespace}/${pod}:${port} ended: ${seen.trim()}`));
    });
  });
}

function parseMetrics(pod: string, text: string): PodMetrics {
  const lastUsed = new Map<string, number>();
  let checked = false;
  for (const line of text.split("\n")) {
    if (line.startsWith("journal_intake_auth_mode{")) checked = true;
    const m = /^journal_intake_credential_last_used_timestamp_seconds\{([^}]*)\} (\S+)$/.exec(line);
    if (!m) continue;
    const labels = Object.fromEntries([...m[1].matchAll(/(\w+)="([^"]*)"/g)].map((l) => [l[1], l[2]]));
    if (labels.kind === "token") lastUsed.set(`${labels.name}/${labels.id}`, Number(m[2]));
  }
  return { pod, checked, lastUsed };
}

async function podMetrics(cluster: Cluster, namespace: string, selector: string, port: number): Promise<PodMetrics[]> {
  const out: PodMetrics[] = [];
  for (const pod of await runningPods(cluster, namespace, selector)) {
    const { child, local } = await forward(cluster, namespace, pod, port);
    try {
      const response = await fetch(`http://127.0.0.1:${local}/metrics`, { signal: AbortSignal.timeout(10_000) });
      if (!response.ok) throw new Error(`metrics of ${pod}: HTTP ${response.status}`);
      out.push(parseMetrics(pod, await response.text()));
    } finally {
      child.kill();
    }
  }
  return out;
}

function tokenID(hash: string): string {
  return hash.slice(0, 12);
}

async function issue(o: Options) {
  if (!o.senderNamespace) throw new UsageError("issue needs --sender-namespace");
  const token = randomBytes(32).toString("base64url");
  const hash = createHash("sha256").update(token).digest("hex");
  const id = tokenID(hash);

  const current = await readSecret(o.portal, o.portalNamespace, o.portalSecret);
  const data = { ...(current?.data ?? {}) };
  const before = hashLines(data[o.gateway]);
  say(
    `${o.dryRun ? "would add" : "adding"} the hash of the token ${id} to ${o.portalNamespace}/${o.portalSecret} key ${o.gateway}` +
      (before.length ? `, beside ${before.map(tokenID).join(", ")}` : ""),
  );
  if (!o.dryRun) {
    data[o.gateway] = `${[...before, hash].join("\n")}\n`;
    await writeSecret(o.portal, o.portalNamespace, o.portalSecret, data, current);
    await waitLoaded(o, id);
  }

  const sender = await readSecret(o.sender, o.senderNamespace, o.senderSecret);
  say(
    `${o.dryRun ? "would write" : "writing"} the token ${id} into ${o.senderNamespace}/${o.senderSecret} key Authorization`,
  );
  if (!o.dryRun) {
    await writeSecret(
      o.sender,
      o.senderNamespace,
      o.senderSecret,
      { ...(sender?.data ?? {}), Authorization: token },
      sender,
    );
    if (before.length) {
      say(
        `retire the older tokens once the gateway uses ${id}: bun run hack/otlp-token.ts retire --gateway ${o.gateway} --token <id> --sender-namespace ${o.senderNamespace} --confirm`,
      );
    }
  }
  console.log(id);
}

async function waitLoaded(o: Options, id: string) {
  const deadline = Date.now() + o.wait * 1000;
  for (;;) {
    const pods = await podMetrics(o.portal, o.portalNamespace, o.portalSelector, o.metricsPort);
    const missing = pods.filter((p) => p.checked && !p.lastUsed.has(`${o.gateway}/${id}`)).map((p) => p.pod);
    if (missing.length === 0) {
      say(
        pods.some((p) => p.checked)
          ? `every portal pod has loaded the token ${id}`
          : "no running portal pod checks credentials; nothing to wait for",
      );
      return;
    }
    if (Date.now() > deadline) {
      throw new Error(
        `after ${o.wait} s the portal pods ${missing.join(", ")} have not loaded the token ${id}; the sender's Secret is unchanged. Run issue again once they have, or check their log for "token hashes not reloaded"`,
      );
    }
    say(`waiting for ${missing.join(", ")} to load the token ${id}`);
    await sleep(5000);
  }
}

async function retire(o: Options) {
  if (!o.token) throw new UsageError("retire needs --token");
  if (!o.senderNamespace) throw new UsageError("retire needs --sender-namespace");
  const sender = await readSecret(o.sender, o.senderNamespace, o.senderSecret);
  const sent = sender?.data.Authorization;
  if (sent === undefined) {
    throw new Error(
      `${o.senderNamespace}/${o.senderSecret} ${sender ? "has no key Authorization" : "does not exist"}; name the Secret the gateway's AgentgatewayPolicy reads with --sender-namespace and --sender-secret`,
    );
  }
  if (tokenID(createHash("sha256").update(sent).digest("hex")) === o.token) {
    throw new Error(
      `${o.senderNamespace}/${o.senderSecret} still holds the token ${o.token}; issue a new one and let the gateway take it first`,
    );
  }
  const current = await readSecret(o.portal, o.portalNamespace, o.portalSecret);
  const hashes = hashLines(current?.data[o.gateway]);
  const gone = hashes.filter((h) => tokenID(h) === o.token);
  if (!current || gone.length === 0)
    throw new Error(`${o.portalNamespace}/${o.portalSecret} has no token ${o.token} for ${o.gateway}`);
  const kept = hashes.filter((h) => tokenID(h) !== o.token);
  if (kept.length === 0) throw new Error(`the token ${o.token} is the last one of ${o.gateway}; issue another first`);

  const now = Date.now() / 1000;
  for (const p of await podMetrics(o.portal, o.portalNamespace, o.portalSelector, o.metricsPort)) {
    const used = p.lastUsed.get(`${o.gateway}/${o.token}`) ?? 0;
    if (used > 0 && now - used < o.idle) {
      throw new Error(
        `${p.pod} accepted the token ${o.token} ${Math.round(now - used)} s ago; the gateway still sends it`,
      );
    }
  }

  if (!o.confirm) {
    say(
      `would remove the token ${o.token} of ${o.gateway} from ${o.portalNamespace}/${o.portalSecret}; run with --confirm`,
    );
    return;
  }
  await writeSecret(
    o.portal,
    o.portalNamespace,
    o.portalSecret,
    { ...current.data, [o.gateway]: `${kept.join("\n")}\n` },
    current,
  );
  say(`removed the token ${o.token} of ${o.gateway}; ${kept.map(tokenID).join(", ")} remain`);
}

class UsageError extends Error {}

type Options = {
  gateway: string;
  portal: Cluster;
  portalNamespace: string;
  portalSecret: string;
  portalSelector: string;
  sender: Cluster;
  senderNamespace?: string;
  senderSecret: string;
  metricsPort: number;
  wait: number;
  token?: string;
  idle: number;
  dryRun: boolean;
  confirm: boolean;
};

function parse() {
  try {
    return parseArgs({
      args: Bun.argv.slice(2),
      allowPositionals: true,
      strict: true,
      options: {
        gateway: { type: "string" },
        "portal-namespace": { type: "string", default: "agentgateway-portal" },
        "portal-secret": { type: "string", default: "agentgateway-portal-otlp-tokens" },
        "portal-selector": { type: "string", default: "app.kubernetes.io/name=agentgateway-portal" },
        "portal-kubeconfig": { type: "string" },
        "portal-context": { type: "string" },
        "sender-namespace": { type: "string" },
        "sender-secret": { type: "string", default: "agentgateway-portal-otlp-token" },
        "sender-kubeconfig": { type: "string" },
        "sender-context": { type: "string" },
        "metrics-port": { type: "string", default: "9090" },
        wait: { type: "string", default: "300" },
        token: { type: "string" },
        idle: { type: "string", default: "300" },
        "dry-run": { type: "boolean", default: false },
        confirm: { type: "boolean", default: false },
        help: { type: "boolean", short: "h", default: false },
      },
    });
  } catch (error) {
    throw new UsageError((error as Error).message);
  }
}

function options(): { command: string; o: Options } | undefined {
  const { values, positionals } = parse();
  if (values.help) return undefined;
  const [command] = positionals;
  if (positionals.length !== 1 || !["issue", "retire"].includes(command))
    throw new UsageError("name one command: issue or retire");
  if (!values.gateway || !/^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$/.test(values.gateway)) {
    throw new UsageError("--gateway must be a gateway name such as default or staging");
  }
  const number = (name: string, v: string) => {
    const n = Number(v);
    if (!Number.isInteger(n) || n < 0) throw new UsageError(`--${name} must be a whole number`);
    return n;
  };
  const portal = { kubeconfig: values["portal-kubeconfig"], context: values["portal-context"] };
  return {
    command,
    o: {
      gateway: values.gateway,
      portal,
      portalNamespace: values["portal-namespace"],
      portalSecret: values["portal-secret"],
      portalSelector: values["portal-selector"],
      sender: {
        kubeconfig: values["sender-kubeconfig"] ?? portal.kubeconfig,
        context: values["sender-context"] ?? portal.context,
      },
      senderNamespace: values["sender-namespace"],
      senderSecret: values["sender-secret"],
      metricsPort: number("metrics-port", values["metrics-port"]),
      wait: number("wait", values.wait),
      token: values.token,
      idle: number("idle", values.idle),
      dryRun: values["dry-run"],
      confirm: values.confirm,
    },
  };
}

try {
  const parsed = options();
  if (!parsed) console.log(HELP);
  else if (parsed.command === "issue") await issue(parsed.o);
  else await retire(parsed.o);
} catch (error) {
  console.error((error as Error).message);
  if (error instanceof UsageError) console.error(`\n${HELP}`);
  process.exitCode = error instanceof UsageError ? 2 : 1;
}
