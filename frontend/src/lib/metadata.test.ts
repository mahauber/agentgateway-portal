import { describe, expect, it } from "vitest";
import {
  contactDetail,
  contactLabel,
  metadataFromQuery,
  metadataParams,
  metadataText,
  metadataValueError,
  sameContact,
  sameMetadata,
} from "./metadata";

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

  it("compares every field", () => {
    expect(sameContact({ kind: "person", email: "a@example.org" }, { kind: "person", email: "a@example.org" })).toBe(
      true,
    );
    expect(sameContact({ kind: "person", email: "a@example.org" }, { kind: "group", email: "a@example.org" })).toBe(
      false,
    );
    expect(sameContact(null, undefined)).toBe(true);
  });
});
