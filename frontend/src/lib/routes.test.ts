import { describe, expect, it } from "vitest";
import signIn from "../../../internal/auth/auth.go?raw";
import spa from "../../../internal/server/spa.go?raw";
import { keyPath, loginPath, shouldIntercept, withQuery } from "./links";
import { documentTitle, matchRoute, navSection, PATHS } from "./routes";

describe("the server's lists of pages", () => {
  const served = /case (.*"index\.html".*):/.exec(spa)?.[1] ?? "";
  const returned = /returnPathPattern\s*=.*`\^\/\(\?:([^`]*)\)\?\$`/.exec(signIn)?.[1] ?? "";

  it.each(PATHS)("%s loads directly and after a sign-in", (path) => {
    const name = path.slice(1);
    expect(served.split(", ")).toContain(`"${name}"`);
    if (name) expect(returned.split("|")).toContain(name);
  });
});

describe("matchRoute", () => {
  it("knows the five screens", () => {
    expect(matchRoute("/")).toEqual({ page: "keys" });
    expect(matchRoute("/audit")).toEqual({ page: "audit" });
    expect(matchRoute("/calls")).toEqual({ page: "calls" });
    expect(matchRoute("/audit/")).toEqual({ page: "audit" });
    expect(matchRoute("/costs")).toEqual({ page: "costs" });
    expect(matchRoute("/usage")).toEqual({ page: "usage" });
    expect(matchRoute("/my-usage")).toEqual({ page: "myUsage" });
    expect(matchRoute("/keys/opencode-team-alpha")).toEqual({ page: "key", name: "opencode-team-alpha" });
  });

  it("decodes key names and refuses anything else", () => {
    expect(matchRoute(keyPath("a b"))).toEqual({ page: "key", name: "a b" });
    expect(matchRoute("/keys/%E0%A4%A")).toEqual({ page: "notFound" });
    expect(matchRoute("/keys")).toEqual({ page: "notFound" });
    expect(matchRoute("/keys/a/b")).toEqual({ page: "notFound" });
    expect(matchRoute("/admin")).toEqual({ page: "notFound" });
    expect(matchRoute("/mine")).toEqual({ page: "notFound" });
  });

  it("marks a key page as part of the keys section", () => {
    expect(navSection({ page: "key", name: "x" })).toBe("keys");
    expect(navSection({ page: "audit" })).toBe("audit");
  });
});

describe("withQuery", () => {
  it("drops empty values", () => {
    expect(withQuery("/audit", { month: "2026-12", action: "", actor: undefined, key: null })).toBe(
      "/audit?month=2026-12",
    );
    expect(withQuery("/audit", {})).toBe("/audit");
  });
});

describe("loginPath", () => {
  it("names the page to return to after the sign-in", () => {
    expect(loginPath({ pathname: "/", search: "" })).toBe("/auth/login");
    expect(loginPath({ pathname: "/keys/team-a", search: "" })).toBe("/auth/login?return=%2Fkeys%2Fteam-a");
    expect(loginPath({ pathname: "/audit", search: "?month=2026-11&actor=admin1" })).toBe(
      "/auth/login?return=%2Faudit%3Fmonth%3D2026-11%26actor%3Dadmin1",
    );
  });
});

describe("shouldIntercept", () => {
  const here = { origin: "https://portal.example.com", pathname: "/", search: "" };

  it("routes in-app links on the client", () => {
    expect(shouldIntercept("https://portal.example.com/keys/demo", here)).toBe(true);
    expect(shouldIntercept("/audit?month=2026-11", here)).toBe(true);
  });

  it("leaves the API, sign-in, other origins and in-page anchors to the browser", () => {
    expect(shouldIntercept("/api/v1/audit.csv", here)).toBe(false);
    expect(shouldIntercept("/auth/login", here)).toBe(false);
    expect(shouldIntercept("https://example.org/", here)).toBe(false);
    expect(shouldIntercept("/#main", here)).toBe(false);
  });
});

describe("documentTitle", () => {
  it("names the page and the portal", () => {
    expect(documentTitle("Audit log")).toBe("Audit log · Portal for agentgateway");
  });
});
