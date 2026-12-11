import { mkdir, readdir } from "node:fs/promises";
import { join } from "node:path";
import { parseArgs } from "node:util";

const HELP = `Usage: bun run hack/crd-schemas.ts --crds <dir> --output <dir>

Writes the schema of every served version of the CustomResourceDefinitions in the YAML files of
<crds> as JSON Schema for kubeconform, named <kind>_<version>.json in lower case. Objects with
properties reject properties not in the schema unless the CRD preserves unknown fields there;
apiVersion, kind and metadata are allowed at the top.

  --crds <dir>    folder with CRD manifests (*.yaml)
  --output <dir>  folder for the schemas; created if missing`;

type Schema = Record<string, unknown>;

type Crd = {
  kind?: string;
  spec?: {
    names: { kind: string };
    versions: { name: string; served: boolean; schema?: { openAPIV3Schema?: Schema } }[];
  };
};

function closed(node: unknown): unknown {
  if (Array.isArray(node)) return node.map(closed);
  if (node === null || typeof node !== "object") return node;
  const result: Schema = {};
  for (const [key, value] of Object.entries(node)) result[key] = closed(value);
  if (
    result.properties !== undefined &&
    result.additionalProperties === undefined &&
    result["x-kubernetes-preserve-unknown-fields"] !== true
  ) {
    result.additionalProperties = false;
  }
  return result;
}

function withTop(schema: Schema): Schema {
  const top = { apiVersion: { type: "string" }, kind: { type: "string" }, metadata: { type: "object" } };
  return { ...schema, properties: { ...top, ...((schema.properties as Schema) ?? {}) } };
}

const { values } = parseArgs({
  args: Bun.argv.slice(2),
  options: {
    crds: { type: "string" },
    output: { type: "string" },
    help: { type: "boolean", short: "h", default: false },
  },
  strict: true,
});

if (values.help) {
  console.log(HELP);
} else if (!values.crds || !values.output) {
  console.error(HELP);
  process.exitCode = 2;
} else {
  await mkdir(values.output, { recursive: true });
  let written = 0;
  for (const name of (await readdir(values.crds)).filter((f) => f.endsWith(".yaml")).sort()) {
    const parsed: unknown = Bun.YAML.parse(await Bun.file(join(values.crds, name)).text());
    for (const crd of (Array.isArray(parsed) ? parsed : [parsed]) as (Crd | null)[]) {
      if (crd?.kind !== "CustomResourceDefinition" || !crd.spec) continue;
      for (const version of crd.spec.versions) {
        const schema = version.schema?.openAPIV3Schema;
        if (!version.served || !schema) continue;
        const file = join(values.output, `${crd.spec.names.kind}_${version.name}.json`.toLowerCase());
        await Bun.write(file, JSON.stringify(closed(withTop(schema))));
        written++;
      }
    }
  }
  if (written === 0) {
    console.error(`no CustomResourceDefinition found in ${values.crds}`);
    process.exitCode = 1;
  }
}
