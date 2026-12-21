import { describe, expect, it } from "vitest";
import { ownerForm } from "./keyform";
import {
  contactAddress,
  contactDetail,
  contactLabel,
  isBound,
  metadataFromQuery,
  metadataParams,
  metadataText,
  metadataValueError,
  sameContact,
  sameMetadata,
} from "./metadata";
import type { Contact } from "./types";

describe("metadata", () => {
  it("maps pairs to and from query parameters", () => {
    expect(metadataParams({ project: "search" })).toEqual({ "metadata.project": "search" });
    const query = new URLSearchParams("metadata.project=%20search%20&metadata.team=a&metadata.environment=");
    expect(metadataFromQuery(query, ["project", "environment"])).toEqual({ project: "search" });
  });

  it("writes pairs sorted by name and compares them", () => {
    expect(metadataText({ project: "search", environment: "prod" })).toBe("environment: prod · project: search");
    expect(metadataText(undefined)).toBe("");
    expect(sameMetadata({ a: "1", b: "2" }, { b: "2", a: "1" })).toBe(true);
    expect(sameMetadata({}, undefined)).toBe(true);
    expect(sameMetadata({ a: "1" }, { a: "2" })).toBe(false);
  });

  it("checks values as the server does", () => {
    expect(metadataValueError("a".repeat(128))).toBe("");
    expect(metadataValueError("a".repeat(129))).toBe("At most 128 characters.");
    expect(metadataValueError("a\tb")).toBe("No control characters.");
  });
});

describe("contacts", () => {
  it("names a contact by its name, else its address or subject", () => {
    expect(contactLabel({ kind: "group", email: "team@example.org", name: "Team" })).toBe("Team");
    expect(contactLabel({ kind: "person", email: "ada@example.org" })).toBe("ada@example.org");
    expect(contactLabel({ kind: "subject", subject: "f3a1" })).toBe("f3a1");
    expect(contactLabel(null)).toBe("–");
    expect(contactDetail({ kind: "group", email: "team@example.org", name: "Team" })).toBe("group · team@example.org");
    expect(contactDetail({ kind: "subject", subject: "f3a1" })).toBe("OIDC subject · f3a1");
  });

  it("shows a group by its group and its contact address, and a group from before the field group by its address", () => {
    const group = { kind: "group" as const, group: "/platform/search", email: "search@example.org" };
    expect(contactLabel(group)).toBe("/platform/search");
    expect(contactDetail(group)).toBe("group · /platform/search · search@example.org");
    expect(contactDetail({ kind: "group", group: "3f2c8a1e" })).toBe("group · 3f2c8a1e");
    expect(contactAddress(group)).toBe("/platform/search");
    expect(contactAddress({ kind: "group", email: "team@example.org" })).toBe("team@example.org");
    expect(ownerForm({ kind: "group", email: "team@example.org" })).toMatchObject({
      ownerAddress: "team@example.org",
      ownerContact: "team@example.org",
    });
    expect(ownerForm(group)).toMatchObject({ ownerAddress: "/platform/search", ownerContact: "search@example.org" });
  });

  it("compares every field", () => {
    expect(sameContact({ kind: "group", group: "a" }, { kind: "group", email: "a" })).toBe(false);
    expect(sameContact({ kind: "person", email: "a@example.org" }, { kind: "person", email: "a@example.org" })).toBe(
      true,
    );
    expect(sameContact({ kind: "person", email: "a@example.org" }, { kind: "group", email: "a@example.org" })).toBe(
      false,
    );
    expect(sameContact(null, undefined)).toBe(true);
  });

  it("leaves the binding of a person out, which no edit sends", () => {
    const bound: Contact = {
      kind: "person",
      email: "a@example.org",
      subject: "s1",
      issuer: "https://id.example",
      bound_at: "2026-12-20T09:00:00Z",
    };
    expect(sameContact({ kind: "person", email: "a@example.org" }, bound)).toBe(true);
    expect(sameContact({ kind: "person", email: "b@example.org" }, bound)).toBe(false);
    expect(
      sameContact(
        { kind: "person", email: "a@example.org" },
        { kind: "person", email: "a@example.org", ambiguous_since: "2026-12-20T09:00:00Z" },
      ),
    ).toBe(true);
    expect(sameContact({ kind: "subject", subject: "s1" }, { kind: "subject", subject: "s2" })).toBe(false);
    expect(isBound(bound)).toBe(true);
    expect(isBound({ kind: "person", email: "a@example.org" })).toBe(false);
    expect(isBound({ kind: "subject", subject: "s1", issuer: "https://id.example" })).toBe(false);
    expect(isBound(null)).toBe(false);
  });
});
