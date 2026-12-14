import { readFile } from "node:fs/promises";
import { parseArgs } from "node:util";

const DATABASE_FILE = "databases/agentgateway-portal.yaml";

const HELP = `Usage: bun run hack/superset-import.ts --url <superset> --bundle <zip> --username <user> --password-file <file> [--database-password-file <file>]

Imports a bundle of hack/superset-pack.ts into Superset through its REST API: signs in at
/api/v1/security/login with a database user of Superset (provider db), fetches a CSRF token and posts
the bundle to /api/v1/assets/import/, which creates or overwrites every asset of the bundle. The
password of the role focus_reader, read from --database-password-file, goes with the import for the
database connection; without it Superset keeps the password of a connection it already has and refuses
a new one. Prints Superset's answer and fails on anything but 200.`;

async function secret(path: string): Promise<string> {
  return (await readFile(path, "utf8")).trim();
}

async function expectOK(response: Response, what: string): Promise<string> {
  const text = await response.text();
  if (!response.ok) throw new Error(`${what}: HTTP ${response.status} ${text.slice(0, 500)}`);
  return text;
}

async function main() {
  const { values } = parseArgs({
    args: Bun.argv.slice(2),
    options: {
      url: { type: "string" },
      bundle: { type: "string" },
      username: { type: "string" },
      "password-file": { type: "string" },
      "database-password-file": { type: "string" },
      help: { type: "boolean", short: "h", default: false },
    },
    strict: true,
  });
  if (values.help) {
    console.log(HELP);
    return;
  }
  const { url, bundle, username } = values;
  const passwordFile = values["password-file"];
  if (!url || !bundle || !username || !passwordFile) throw new Error(`missing an option\n\n${HELP}`);
  const base = url.replace(/\/+$/, "");

  const login = await fetch(`${base}/api/v1/security/login`, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ username, password: await secret(passwordFile), provider: "db", refresh: false }),
  });
  const token = (JSON.parse(await expectOK(login, "sign-in")) as { access_token: string }).access_token;

  const csrf = await fetch(`${base}/api/v1/security/csrf_token/`, { headers: { authorization: `Bearer ${token}` } });
  const csrfToken = (JSON.parse(await expectOK(csrf, "CSRF token")) as { result: string }).result;
  const cookie = csrf.headers
    .getSetCookie()
    .map((line) => line.split(";")[0])
    .join("; ");

  const form = new FormData();
  form.append("bundle", new Blob([await readFile(bundle)], { type: "application/zip" }), "assets.zip");
  if (values["database-password-file"]) {
    form.append("passwords", JSON.stringify({ [DATABASE_FILE]: await secret(values["database-password-file"]) }));
  }
  const imported = await fetch(`${base}/api/v1/assets/import/`, {
    method: "POST",
    headers: { authorization: `Bearer ${token}`, "x-csrftoken": csrfToken, cookie, referer: `${base}/` },
    body: form,
  });
  console.log(await expectOK(imported, "import"));
}

try {
  await main();
} catch (error) {
  console.error((error as Error).message);
  process.exitCode = 1;
}
