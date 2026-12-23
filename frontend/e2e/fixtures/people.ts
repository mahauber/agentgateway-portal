import type { Erasure, ErasurePreview, NamedId, PeopleFound, PersonIds } from "../../src/lib/types.ts";

const ISSUER = "https://id.example.org";
const MARA = "9b1d4c52-73aa-4e0c-9d1f-2f6b8c0e7a15";
const NAMESAKE = "5e07f3d8-1c64-4b7e-8a90-c3d2e1f4b6a7";

export const PEOPLE: PeopleFound = {
  journal_ids: [
    { id: MARA, name: "Mara Linden", first_month: "2026-01", last_month: "2026-12", calls: 1843 },
    { id: NAMESAKE, name: "Mara Linden", first_month: "2026-10", last_month: "2026-12", calls: 212 },
  ],
  sign_ins: [
    {
      subject: "kT3xq0-linden",
      issuer: ISSUER,
      name: "Mara Linden",
      email: "mara.linden@example.org",
      journal_id: MARA,
    },
  ],
  owners: [
    {
      kind: "person",
      email: "mara.linden@example.org",
      name: "Linden, Mara",
      names: ["Linden, Mara"],
      keys: ["default/release-notes-bot", "default/docs-assistant"],
    },
  ],
  truncated: false,
};

export const NOTHING_FOUND: PeopleFound = { journal_ids: [], sign_ins: [], owners: [], truncated: false };

export const PREVIEW: Pick<ErasurePreview, "counts" | "left" | "blocked" | "by_address"> = {
  counts: {
    calls: 164,
    daily_sums: 412,
    sessions: 1,
    budget_requests: 2,
    budget_actions: 3,
    alerts: 1,
    keys: 1,
    key_actions: 9,
  },
  left: { own_actions: 4, budget_amounts: 1 },
  blocked: [],
  by_address: [{ gateway: "default", key: "docs-assistant" }],
};

export function namedIds(ids: PersonIds): NamedId[] {
  const same = (a: string | undefined, b: string) => a?.toLowerCase() === b.toLowerCase();
  return [
    ...ids.journal_ids.map((id) => ({
      kind: "journal_id" as const,
      id,
      names: PEOPLE.journal_ids.filter((j) => j.id === id).map((j) => j.name),
    })),
    ...ids.sign_ins.map((s) => ({
      kind: "sign_in" as const,
      id: s.subject,
      issuer: s.issuer,
      names: PEOPLE.sign_ins.filter((f) => f.subject === s.subject && f.issuer === s.issuer).map((f) => f.name),
    })),
    ...ids.emails.map((email) => ({
      kind: "email" as const,
      id: email,
      names: [
        ...PEOPLE.owners.filter((o) => same(o.email, email)).flatMap((o) => o.names ?? []),
        ...PEOPLE.sign_ins.filter((s) => same(s.email, email)).map((s) => s.name),
      ],
    })),
  ];
}

export function erasures(): Erasure[] {
  return [
    {
      id: 3,
      created: "2026-12-11T08:20:00Z",
      by: { name: "admin2", subject: "77aa41-admin2" },
      reason: "Case 2026-112",
      state: "open",
      actions: "keep",
      counts: { calls: 38, daily_sums: 97, sessions: 1, key_actions: 4 },
      left: { own_actions: 2 },
      passes: 6,
      first_pass_at: "2026-12-11T08:20:12Z",
      last_pass_at: "2026-12-11T13:20:12Z",
      next_pass_at: "2026-12-11T14:20:12Z",
      done_at: null,
      errors: {},
    },
    {
      id: 2,
      created: "2026-12-03T09:05:00Z",
      by: { name: "admin1", subject: "0b6f3c1e-admin1" },
      reason: "Case 2026-107",
      state: "failed",
      actions: "keep",
      counts: {},
      left: {},
      passes: 0,
      first_pass_at: null,
      last_pass_at: "2026-12-03T09:05:11Z",
      next_pass_at: null,
      done_at: "2026-12-03T09:05:11Z",
      errors: { working_key: 1 },
    },
    {
      id: 1,
      created: "2026-11-24T13:40:00Z",
      by: { name: "admin1", subject: "0b6f3c1e-admin1" },
      reason: "Case 2026-098",
      state: "done",
      actions: "keep",
      counts: {
        calls: 251,
        daily_sums: 630,
        sessions: 2,
        budget_requests: 1,
        keys: 2,
        key_actions: 14,
        calls_deleted: 251,
      },
      left: { shared_address: 2, own_actions: 5 },
      passes: 25,
      first_pass_at: "2026-11-24T13:40:09Z",
      last_pass_at: "2026-11-25T13:40:09Z",
      next_pass_at: null,
      done_at: "2026-11-25T13:40:10Z",
      errors: {},
    },
  ];
}
