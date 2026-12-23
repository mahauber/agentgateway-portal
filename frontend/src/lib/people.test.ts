import { describe, expect, it } from "vitest";
import { actorName } from "./keys";
import { contactDetail, contactLabel } from "./metadata";
import {
  type Candidate,
  changeLines,
  checkId,
  checkReason,
  differentNames,
  erasureState,
  errorLines,
  groupFound,
  hasName,
  holds,
  isEmpty,
  leaveOut,
  leftLines,
  namesById,
  noIds,
  personName,
  refsOf,
  sharesName,
  withId,
  withName,
  withoutId,
  withoutName,
} from "./people";
import type { Erasure, PeopleFound } from "./types";
import { rowLabel } from "./usage";

const ISSUER = "https://id.example.org";
const RANDOM = `erased-${"0a".repeat(16)}`;

const found = (over: Partial<PeopleFound>): PeopleFound => ({
  journal_ids: [],
  sign_ins: [],
  owners: [],
  truncated: false,
  ...over,
});
const journal = (id: string, name = "") => ({ id, name, first_month: "2026-10", last_month: "2026-12", calls: 1200 });
const signIn = (subject: string, name: string, email = "", journal_id = "") => ({
  subject,
  issuer: ISSUER,
  name,
  email,
  journal_id,
});
const values = (list: Candidate[]) => list.map((c) => `${c.kind} ${c.value}`);

describe("groupFound", () => {
  it("puts together what the portal ties together", () => {
    const groups = groupFound(
      found({
        journal_ids: [journal("j-1", "Anna Berg"), journal("j-2", "Anna Berg"), journal("j-3")],
        sign_ins: [signIn("s-1", "anna berg", "Anna@example.org", "j-1"), signIn("j-2", "A. Berg")],
        owners: [
          { kind: "person", email: "anna@example.org", name: "Berg, Anna", names: ["Berg, Anna"], keys: ["default/a"] },
          { kind: "group", email: "desk@example.org", keys: ["default/b", "eu/c", "default/d", "default/e"] },
        ],
      }),
    );
    expect(groups.map((g) => values(g.candidates))).toEqual([
      ["journal_id j-1", "sign_in s-1", "email Anna@example.org"],
      ["journal_id j-2", "sign_in j-2"],
      ["journal_id j-3"],
      ["email desk@example.org"],
    ]);
    expect(groups.map((g) => g.names)).toEqual([["Anna Berg", "Berg, Anna"], ["Anna Berg", "A. Berg"], [], []]);
    expect(groups[0].candidates.map((c) => c.detail)).toEqual([
      "1,200 calls · 2026-10 to 2026-12",
      "",
      "of a sign-in · owner of a",
    ]);
    expect(groups[2].candidates[0].detail).toContain("no name recorded");
    expect(groups[3].candidates[0].detail).toBe("contact of the group of b, eu/c, d and 1 more");
    expect(groups.map((g) => sharesName(g, groups))).toEqual([true, true, false, false]);
  });

  it("joins a bound owner's address with the sign-in", () => {
    const owner = {
      kind: "person" as const,
      email: "a@example.org",
      subject: "s-1",
      issuer: ISSUER,
      keys: ["default/a"],
    };
    const groups = groupFound(found({ owners: [owner] }));
    expect(groups.map((g) => values(g.candidates))).toEqual([["sign_in s-1", "email a@example.org"]]);
  });
});

describe("the confirmed ids", () => {
  const ref = (kind: Candidate["kind"], value: string, issuer = "") => ({ kind, value, issuer });

  it("holds each id once, addresses without regard to case", () => {
    let ids = noIds();
    for (const r of [ref("journal_id", "j"), ref("sign_in", "s", ISSUER), ref("email", "a@example.org")]) {
      ids = withId(withId(ids, r), r);
    }
    ids = withName(withName(withId(ids, ref("email", "A@Example.org")), "Berg, Anna"), "berg, anna");
    expect(ids).toEqual({
      journal_ids: ["j"],
      sign_ins: [{ subject: "s", issuer: ISSUER }],
      emails: ["a@example.org"],
      names: ["Berg, Anna"],
    });
    expect(holds(ids, ref("sign_in", "s", "https://other"))).toBe(false);
    expect(hasName(withoutName(ids, "BERG, ANNA"), "Berg, Anna")).toBe(false);
    expect(refsOf(withoutId(ids, ref("sign_in", "s", "https://other"))).length).toBe(3);
    const rest = leaveOut(ids, { ...noIds(), journal_ids: ["j"], emails: ["A@example.org"] });
    expect(refsOf(rest)).toEqual([ref("sign_in", "s", ISSUER)]);
    expect(isEmpty(leaveOut(ids, ids))).toBe(true);
  });

  it("checks an id and the reason", () => {
    expect(checkId(ref("journal_id", ""))).not.toBe("");
    expect(checkId(ref("sign_in", "s"))).toContain("issuer");
    expect(checkId(ref("email", "anna"))).not.toBe("");
    expect(checkId(ref("sign_in", "s", ISSUER)) + checkId(ref("email", "a@example.org"))).toBe("");
    const ids = { ...noIds(), journal_ids: ["J-1"], names: ["Berg, Anna"] };
    expect(checkReason(" ", ids)).toBe("A reason is required.");
    expect(checkReason("for berg, anna", ids)).toContain("must not name");
    expect(checkReason("for j-1", ids)).toContain("must not name");
    expect(checkReason("Case 2026-114", ids)).toBe("");
  });

  it("finds a recorded name in the reason, whole words in any order", () => {
    const ids = { ...noIds(), journal_ids: ["J-1"] };
    const recorded = [{ kind: "email" as const, id: "a@example.org", names: ["Olga Alt", "O'Brien", "Al", "-"] }];
    const refused = (reason: string) => checkReason(reason, ids, recorded) !== "";
    expect(["Olga Alt left the company", "for Alt, Olga.", "asked by o'brien", "Al asked"].map(refused)).toEqual([
      true,
      true,
      true,
      true,
    ]);
    expect(["Olgas case", "Olga asked, Alt wrote", "All of it - case 7"].map(refused)).toEqual([false, false, false]);
  });

  it("warns of different names, also with one id, but not of another order or case", () => {
    expect(differentNames([])).toEqual([]);
    expect(differentNames(["Mara Linden", "Linden, Mara", "MARA  LINDEN"])).toEqual([]);
    expect(differentNames(["Olga Alt", "alt, olga", "Oskar Alt"])).toEqual(["Olga Alt", "Oskar Alt"]);
    const [group] = groupFound(
      found({ owners: [{ kind: "person", email: "a@x.org", names: ["Olga", "Oskar"], keys: [] }] }),
    );
    expect(differentNames(group.names)).toEqual(["Olga", "Oskar"]);
    const named = { kind: "journal_id" as const, id: "a", names: ["Anna"] };
    expect(namesById([named]).get('["journal_id","a",""]')).toEqual(["Anna"]);
  });
});

describe("an erasure in words", () => {
  const erasure = (over: Partial<Erasure>): Erasure => ({
    id: 1,
    created: "2026-12-11T10:00:00Z",
    by: { name: "admin1", subject: "s" },
    reason: "Case",
    state: "open",
    actions: "keep",
    counts: {},
    left: {},
    passes: 0,
    first_pass_at: null,
    last_pass_at: null,
    next_pass_at: null,
    done_at: null,
    errors: {},
    ...over,
  });

  it("names what changed, what stays and what went wrong", () => {
    expect(changeLines({ keys: 1, daily_sums: 1200, calls: 1, sessions: 0, carry_overs: 2, budget_tiers: 1 })).toEqual([
      "1 call",
      "1,200 daily sums",
      "1 budget tier",
      "2 carry-overs between tiers",
      "1 key Secret",
    ]);
    expect(leftLines({ own_actions: 2, new_code: 1 })).toEqual([
      { code: "own_actions", text: "2 own actions", why: expect.stringContaining("audit log") },
      { code: "new_code", text: "1 new_code", why: "" },
    ]);
    expect(errorLines({ gateway_unavailable: 2, new_code: 1, internal: 0 })).toEqual([
      "A gateway could not be read or written.",
      "new_code",
    ]);
  });

  it("has a state", () => {
    const label = (over: Partial<Erasure>) => erasureState(erasure(over)).label;
    expect(label({})).toBe("Waiting");
    expect(label({ passes: 2 })).toBe("Running");
    expect(label({ passes: 2, errors: { internal: 1 } })).toBe("Trying again");
    expect(label({ state: "done" })).toBe("Done");
    expect(label({ state: "failed", errors: { working_key: 1 } })).toBe("Refused");
  });
});

describe("an erased person", () => {
  it("has a name instead of the id", () => {
    expect([personName("erased"), personName(RANDOM), personName("erased-minds"), personName("Anna")]).toEqual([
      "Erased person",
      "Erased person",
      "erased-minds",
      "Anna",
    ]);
    expect(contactLabel({ kind: "subject", subject: "erased" })).toBe("Erased person");
    expect(contactDetail({ kind: "subject", subject: "erased" })).toBe("");
    expect(contactLabel({ kind: "group", group: "erased" })).toBe("erased");
    expect(actorName({ actor: "erased" })).toBe("Erased person");
    const row = { id: RANDOM, name: "" } as Parameters<typeof rowLabel>[1];
    expect([rowLabel("person", row), rowLabel("key", { ...row, id: "erased" })]).toEqual(["Erased person", "erased"]);
  });
});
