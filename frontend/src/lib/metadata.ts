import type { Params } from "./links";
import { ERASED_PERSON, isErased } from "./people";
import type { Contact, ContactKind, Metadata } from "./types";

export const METADATA_PARAM = "metadata.";
export const MAX_METADATA_VALUE = 128;
export const MAX_GROUP = 256;

export const CONTACT_KINDS: { value: ContactKind; label: string }[] = [
  { value: "person", label: "Person" },
  { value: "group", label: "Group" },
  { value: "subject", label: "OIDC subject" },
];

export const OWNER_LABELS: Record<ContactKind, string> = {
  person: "E-mail address of the owner",
  group: "Group as the groups claim carries it",
  subject: "Subject of the owner",
};

export const OWNER_PLACEHOLDERS: Record<ContactKind, string> = {
  person: "name@example.org",
  group: "e-mail, name, /path or ID",
  subject: "Subject at the identity provider",
};

export function metadataParams(metadata: Metadata): Params {
  return Object.fromEntries(Object.entries(metadata).map(([name, value]) => [METADATA_PARAM + name, value]));
}

export function metadataFromQuery(query: URLSearchParams, names: string[]): Metadata {
  const out: Metadata = {};
  for (const name of names) {
    const value = query.get(METADATA_PARAM + name)?.trim();
    if (value) out[name] = value;
  }
  return out;
}

export function metadataEntries(metadata: Metadata | null | undefined): [string, string][] {
  return Object.entries(metadata ?? {}).sort(([a], [b]) => a.localeCompare(b));
}

export function metadataText(metadata: Metadata | null | undefined): string {
  return metadataEntries(metadata)
    .map(([name, value]) => `${name}: ${value}`)
    .join(" · ");
}

export function sameMetadata(a: Metadata | null | undefined, b: Metadata | null | undefined): boolean {
  return JSON.stringify(metadataEntries(a)) === JSON.stringify(metadataEntries(b));
}

export function metadataValueError(value: string): string {
  if ([...value].length > MAX_METADATA_VALUE) return `At most ${MAX_METADATA_VALUE} characters.`;
  if (/\p{Cc}/u.test(value)) return "No control characters.";
  return "";
}

export function contactLabel(contact: Contact | null | undefined): string {
  if (!contact) return "–";
  if (contact.kind === "subject" && isErased(contact.subject)) return ERASED_PERSON;
  return contact.name || contact.group || contact.email || contact.subject || "–";
}

export function contactAddress(contact: Contact | null | undefined): string {
  if (!contact) return "";
  if (contact.kind === "subject") return contact.subject ?? "";
  if (contact.kind === "group") return contact.group || (contact.email ?? "");
  return contact.email ?? "";
}

export function contactKindLabel(kind: ContactKind): string {
  return CONTACT_KINDS.find((k) => k.value === kind)?.label ?? kind;
}

export function contactDetail(contact: Contact | null | undefined): string {
  if (!contact || (contact.kind === "subject" && isErased(contact.subject))) return "";
  const parts = [contact.kind === "subject" ? contactKindLabel(contact.kind) : contact.kind];
  const address = contactAddress(contact);
  if (address && address !== contact.name) parts.push(address);
  if (contact.kind === "group" && contact.group && contact.email && contact.email !== contact.group)
    parts.push(contact.email);
  return parts.join(" · ");
}

export function sameContact(a: Contact | null | undefined, b: Contact | null | undefined): boolean {
  const norm = (c: Contact | null | undefined) => {
    if (!c) return "";
    const person = c.kind === "person";
    return [
      c.kind,
      c.email ?? "",
      c.group ?? "",
      person ? "" : (c.subject ?? ""),
      person ? "" : (c.issuer ?? ""),
      c.name ?? "",
    ].join("\u0000");
  };
  return norm(a) === norm(b);
}

export function isBound(contact: Contact | null | undefined): boolean {
  return contact?.kind === "person" && Boolean(contact.subject || contact.issuer || contact.bound_at);
}
