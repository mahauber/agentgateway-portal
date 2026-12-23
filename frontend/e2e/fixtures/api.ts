import type { Page, Request, Route } from "@playwright/test";
import { compareAmounts, sumAmounts } from "../../src/lib/money.ts";
import type {
  AlertEntry,
  AlertList,
  AmountChange,
  AmountRevision,
  AuditRow,
  Budget,
  BudgetPage,
  BudgetRaise,
  BudgetRequest,
  Call,
  Erasure,
  ErasureActions,
  ErasurePreview,
  FocusRecord,
  Issued,
  Key,
  KeyDetail,
  KeyPatch,
  Me,
  ModelsOverview,
  MyGateway,
  MyKey,
  NewBudgetRequest,
  NewKey,
  NewRaise,
  PeopleFound,
  PersonIds,
  RaiseTarget,
  Revision,
  Revoked,
  Role,
  Updated,
  Usage,
  UsageBy,
  UsageRow,
  UsageTable,
} from "../../src/lib/types.ts";
import {
  ALERTS,
  FIXTURES,
  type Fixtures,
  GATEWAYS,
  type MonthlySum,
  PRICE_LOSS,
  STAGING_GATEWAY,
  STAGING_NAMESPACE,
  stagingKeys,
} from "./data.ts";
import { STAGING_MODELS_OVERVIEW } from "./models.ts";
import { erasures, NOTHING_FOUND, namedIds, PEOPLE, PREVIEW } from "./people.ts";

export const TOKEN_REFERENCE =
  "the AgentgatewayPolicy shared/access-log references the AgentgatewayBackend ai-gateway/agentgateway-portal-otlp, which carries this gateway's token for the OTLP intake; it gets the token unless the agentgateway controller runs with AGW_BACKEND_REF_GRANT_MODE=route-and-policy and no ReferenceGrant admits the reference";

export const INTAKE_UNCHECKED =
  "the OTLP intake does not check who sends: anything that reaches its port can write model calls for every gateway (journal.intake.auth in the chart, docs/gateway.md)";

export interface Scenario {
  me?: Me | "signed-out";
  empty?: boolean;
  revokedOnly?: boolean;
  changedByOthers?: boolean;
  journalDown?: boolean;
  noBudgetLimit?: boolean;
  routeOverride?: boolean;
  intakeUnchecked?: boolean;
  tokenReference?: boolean;
  priceLoss?: boolean;
  gateways?: boolean;
  callsDown?: boolean;
  usageDown?: boolean;
  budgetsDown?: boolean;
  budgetsOff?: boolean;
  noPersonId?: boolean;
  noAlertChannels?: boolean;
  creditUnknown?: boolean;
  ambiguousOwner?: boolean;
  exportBusy?: boolean;
  tierChanged?: boolean;
}

export interface Recorded {
  method: string;
  path: string;
  query: URLSearchParams;
  headers: Record<string, string>;
  body: unknown;
}

type EraseInput = PersonIds & { actions: ErasureActions; reason?: string; preview?: boolean };

const ERASED_ID = `erased-${"6f1c".repeat(8)}`;
const MAX_EXPORTS = 2;

function error(route: Route, status: number, code: string, message: string) {
  return route.fulfill({ status, json: { error: { code, message } } });
}

const READ_ROUTES: [RegExp, Role[]][] = [
  [/^\/alerts$/, ["reader"]],
  [/^\/audit(\.csv)?$/, ["reader"]],
  [/^\/budget-requests$/, ["reader"]],
  [/^\/budgets$/, ["reader", "cost_reader"]],
  [/^\/calls$/, ["reader"]],
  [/^\/costs\/summary$/, ["reader", "cost_reader"]],
  [/^\/erasures$/, ["reader"]],
  [/^\/focus(\/preview)?$/, ["reader", "cost_reader"]],
  [/^\/gateway$/, ["reader"]],
  [/^\/gateways$/, ["reader", "cost_reader"]],
  [/^\/keys(\/[^/]+)?$/, ["reader"]],
  [/^\/models(\/overview)?$/, ["reader"]],
  [/^\/usage(\.csv)?$/, ["reader"]],
];

function mayCall(me: Me, method: string, path: string): boolean {
  if (me.admin) return true;
  return (
    method === "GET" &&
    READ_ROUTES.some(([route, roles]) => route.test(path) && roles.some((role) => me.roles.includes(role)))
  );
}

export class MockApi {
  readonly calls: Recorded[] = [];
  readonly refused: string[] = [];
  keys: Key[];
  revoked: Key[];
  revisions: Revision[];
  amountRevisions: AmountRevision[] = [];
  requests: BudgetRequest[] = [];
  budgetPage: BudgetPage;
  alerts: AlertList = structuredClone(ALERTS);
  people: PeopleFound = PEOPLE;
  erasures: Erasure[] = erasures();
  erasurePreview: Partial<ErasurePreview> = {};
  exportsRunning = 0;
  private exportGate: Promise<void> = Promise.resolve();
  private versions = new Map<string, number>();
  private acting: string | null = null;

  readonly scenario: Scenario;
  readonly data: Fixtures;
  readonly gatewayName: string;
  private staging?: MockApi;

  constructor(scenario: Scenario = {}, data: Fixtures = FIXTURES, gatewayName = "default") {
    this.scenario = scenario;
    this.data = data;
    this.gatewayName = gatewayName;
    if (scenario.gateways && gatewayName === "default") {
      this.staging = new MockApi(
        { me: scenario.me },
        {
          ...data,
          namespace: STAGING_NAMESPACE,
          gateway: STAGING_GATEWAY,
          modelsOverview: STAGING_MODELS_OVERVIEW,
          keys: stagingKeys,
          revokedKeys: () => [],
          revisions: () => [],
          budgetRequests: () => [],
        },
        "staging",
      );
    }
    this.keys = scenario.empty || scenario.revokedOnly ? [] : data.keys();
    this.revoked = scenario.empty ? [] : data.revokedKeys();
    if (scenario.journalDown) {
      this.revoked = this.revoked.filter((k) => k.managed);
      for (const k of [...this.keys, ...this.revoked]) {
        Object.assign(k, { spend_month: null, used_percent: null, last_call: null });
      }
    }
    if (scenario.ambiguousOwner) {
      for (const k of this.keys) {
        if (k.name !== "demo" || !k.owner) continue;
        k.owner = { ...k.owner, ambiguous_since: "2026-12-10T08:00:00Z" };
        k.owner_ambiguous = true;
      }
    }
    this.revisions = scenario.empty ? [] : data.revisions();
    this.budgetPage = data.budgets();
    this.amountRevisions = data.amountRevisions?.() ?? [];
    this.requests = scenario.empty ? [] : (data.budgetRequests?.() ?? []);
    for (const k of this.keys) this.versions.set(k.name, 1);
  }

  async install(page: Page) {
    await page.route("**/api/v1/**", (route, request) => this.handle(route, request));
    await page.route("**/auth/**", (route) =>
      route.fulfill({
        contentType: "text/html",
        body: "<!doctype html><title>Sign in</title><h1>Identity provider</h1>",
      }),
    );
  }

  holdExports(): () => void {
    let release = () => {};
    this.exportGate = new Promise((resolve) => {
      release = resolve;
    });
    return release;
  }

  writes(): Recorded[] {
    return this.calls.filter((c) => c.method !== "GET");
  }

  private etag(name: string): string {
    return `"${name}-${this.versions.get(name) ?? 0}"`;
  }

  private bump(name: string) {
    this.versions.set(name, (this.versions.get(name) ?? 0) + 1);
  }

  private revise(name: string, rev: Omit<Revision, "name" | "revision" | "time" | "actor">) {
    const revision = Math.max(0, ...this.revisions.filter((r) => r.name === name).map((r) => r.revision)) + 1;
    this.revisions.push({
      name,
      revision,
      time: this.data.now,
      actor: this.acting ?? this.data.admin.name,
      actor_role: this.acting ? "owner" : "admin",
      ...rev,
    });
  }

  private list(withRevoked: boolean) {
    const base = this.scenario.noAlertChannels ? { ...this.data.limits, alert_channels: [] } : this.data.limits;
    const limits = this.scenario.noBudgetLimit
      ? { ...base, max_monthly_budget: null, default_monthly_budget: "500.00" }
      : base;
    const spend = (keys: Key[]) => sumAmounts(keys.map((k) => k.spend_month ?? "0"));
    const keys = withRevoked ? [...this.keys, ...this.revoked] : this.keys;
    return {
      gateway: this.gatewayName,
      namespace: this.data.namespace,
      limits,
      keys,
      spend_month: this.scenario.journalDown ? null : spend([...this.keys, ...this.revoked]),
      revoked_spend_month: this.scenario.journalDown ? null : spend(this.revoked),
    };
  }

  private detail(key: Key): KeyDetail {
    return {
      key,
      usage: this.scenario.journalDown ? null : this.usage(key),
      revisions: this.revisions.filter((r) => r.name === key.name),
    };
  }

  private usage(key: Key): Usage {
    const usage = this.data.usage(key);
    if (!this.scenario.priceLoss || key.name !== PRICE_LOSS.key) return usage;
    return { ...usage, by_model: [...usage.by_model, ...PRICE_LOSS.byModel], price_losses: PRICE_LOSS.usage };
  }

  private async handle(route: Route, request: Request) {
    const url = new URL(request.url());
    const path = url.pathname.replace(/^\/api\/v1/, "");
    const method = request.method();
    const body = request.postData() ? (request.postDataJSON() as unknown) : undefined;
    this.calls.push({ method, path, query: url.searchParams, headers: request.headers(), body });

    const me = this.scenario.me ?? this.data.admin;
    if (me === "signed-out") return error(route, 401, "unauthenticated", "Sign in first.");
    if (path === "/me" && method === "GET") return route.fulfill({ json: me });
    if (path === "/me/export" && method === "GET") {
      if (this.scenario.exportBusy) {
        return error(route, 429, "busy", "Another export is running, yours or someone else's. Try again in a minute.");
      }
      return route.fulfill({
        json: { format: 1, ids: { journal_ids: [me.name], sign_ins: [], emails: [] } },
        headers: { "Content-Disposition": 'attachment; filename="my-data-2026-12-11.json"' },
      });
    }
    if (path === "/me/usage" && method === "GET") return this.myUsage(route, url.searchParams);
    if (path === "/me/keys" && method === "GET") {
      return route.fulfill({ json: { keys: this.myKeys(me), gateways: this.myGateways() } });
    }
    if (path === "/me/budget-requests" && method === "GET") {
      return route.fulfill({ json: { requests: this.requests.filter((r) => r.requester.name === me.name) } });
    }
    if (path === "/me/budget-requests" && method === "POST") {
      if (request.headers()["x-portal-request"] !== "1") {
        return error(route, 403, "csrf", "The request header X-Portal-Request is missing.");
      }
      return this.openRequest(route, me, url.searchParams.get("gateway") ?? "default", body as NewBudgetRequest);
    }
    const owned = /^\/me\/keys\/([^/]+)(?:\/(rotate|revoke-previous|revoke))?$/.exec(path);
    if (owned && (method === "POST") === Boolean(owned[2]) && ["POST", "PATCH"].includes(method)) {
      if (request.headers()["x-portal-request"] !== "1") {
        return error(route, 403, "csrf", "The request header X-Portal-Request is missing.");
      }
      const gateway = url.searchParams.get("gateway") ?? "default";
      const api = gateway === "staging" && this.staging ? this.staging : gateway === this.gatewayName ? this : null;
      if (!api) return error(route, 404, "unknown_gateway", "no such gateway");
      const ifMatch = request.headers()["if-match"] ?? "";
      return api.ownerAction(route, me, decodeURIComponent(owned[1]), owned[2] ?? "alerts", body, ifMatch);
    }
    if (!mayCall(me, method, path)) {
      this.refused.push(`${method} ${path}`);
      return error(route, 403, "forbidden", "Your roles do not allow this.");
    }
    if (method !== "GET" && request.headers()["x-portal-request"] !== "1") {
      return error(route, 403, "csrf", "The request header X-Portal-Request is missing.");
    }
    if (path === "/gateways") {
      return route.fulfill({ json: { gateways: this.scenario.gateways ? GATEWAYS : GATEWAYS.slice(0, 1) } });
    }
    const gateway = url.searchParams.get("gateway") ?? "";
    const known = this.scenario.gateways ? GATEWAYS.map((g) => g.name) : ["default"];
    if (gateway && !known.includes(gateway)) return error(route, 404, "unknown_gateway", "no such gateway");
    const perGateway = !/^\/(costs|focus|usage)(\/|$)|^\/usage\.csv$/.test(path);
    if (gateway === "staging" && perGateway && this.staging) {
      return this.staging.serve(route, request, url, path, method, body);
    }
    return this.serve(route, request, url, path, method, body);
  }

  private modelsOverview(): ModelsOverview {
    const overview = this.data.modelsOverview;
    if (!this.scenario.journalDown) return overview;
    return {
      ...overview,
      prices_available: false,
      models: overview.models.map((m) => ({ ...m, prices: [], calls: m.routing ? null : "unknown" })),
    };
  }

  async serve(route: Route, request: Request, url: URL, path: string, method: string, body: unknown) {
    const keyMatch = /^\/keys\/([^/]+)(?:\/(rotate|revoke-previous|revoke|owner\/unbind))?$/.exec(path);
    const name = keyMatch ? decodeURIComponent(keyMatch[1]) : "";
    const key = this.keys.find((k) => k.name === name);
    const withRevoked = url.searchParams.get("revoked") === "true";
    const revoked = withRevoked ? this.revoked.find((k) => k.name === name) : undefined;

    if (path === "/keys" && method === "GET") return route.fulfill({ json: this.list(withRevoked) });
    if (path === "/keys" && method === "POST") return this.create(route, body as NewKey);
    if (path === "/models") return route.fulfill({ json: this.data.models });
    if (path === "/models/overview") return route.fulfill({ json: this.modelsOverview() });
    if (path === "/gateway") {
      const gateway = this.scenario.routeOverride
        ? {
            ...this.data.gateway,
            warnings: [this.data.routeOverride],
            budget_mode_warnings: [
              "throttle is offered, but no rate limit descriptor reads apiKey.throttle_requests_per_minute",
            ],
          }
        : this.data.gateway;
      return route.fulfill({
        json: {
          ...gateway,
          ...(this.scenario.intakeUnchecked ? { intake_warning: INTAKE_UNCHECKED } : {}),
          ...(this.scenario.tokenReference ? { token_reference_warnings: [TOKEN_REFERENCE] } : {}),
        },
      });
    }
    if (path === "/audit") return route.fulfill({ json: this.audit(url.searchParams) });
    if (this.scenario.budgetsOff && (path === "/budgets" || path === "/budget-requests"))
      return error(route, 404, "budgets_off", "the portal does not control the budgets of this gateway");
    if (path === "/budgets" && method === "GET") {
      if (!this.scenario.budgetsDown) return route.fulfill({ json: this.budgetPage });
      const amounts = this.budgetPage.amounts.map((a) => ({ ...a, used: null }));
      return route.fulfill({ json: { ...this.budgetPage, amounts, used_unavailable: true } });
    }
    if (path === "/budgets/amounts" && method === "PUT") return this.setAmount(route, body as AmountChange);
    if (path === "/budget-requests" && method === "GET") {
      const month = this.data.now.slice(0, 7);
      return route.fulfill({
        json: {
          gateway: this.gatewayName,
          month,
          months: [month],
          open: this.requests.filter((r) => r.state === "open").length,
          requests: this.requests,
        },
      });
    }
    const declining = /^\/budget-requests\/(\d+)\/decline$/.exec(path);
    if (declining && method === "POST") return this.decline(route, Number(declining[1]), body as { reason: string });
    if (path === "/raises" && method === "POST") return this.raise(route, body as NewRaise);
    if (path === "/audit.csv") {
      return route.fulfill({ contentType: "text/csv", body: "time,key,action,actor,result\n" });
    }
    if (path === "/costs/summary") {
      const gateway = url.searchParams.get("gateway") ?? "";
      const byGateway = [
        {
          gateway: "default",
          cost: (Number(this.data.summary.cost) - 1.2).toFixed(2),
          calls: this.data.summary.calls - 12,
        },
        { gateway: "staging", cost: "1.20", calls: 12 },
      ];
      return route.fulfill({
        json: {
          ...this.data.summary,
          from: url.searchParams.get("from"),
          to: url.searchParams.get("to"),
          price_losses: this.scenario.priceLoss ? PRICE_LOSS.summary : this.data.summary.price_losses,
          ...(this.scenario.gateways
            ? { by_gateway: gateway ? byGateway.filter((g) => g.gateway === gateway) : byGateway }
            : {}),
        },
      });
    }
    if (path === "/calls") return this.callList(route, url.searchParams);
    if (path === "/usage") return this.usageTable(route, url.searchParams);
    if (path === "/usage.csv") {
      return route.fulfill({ contentType: "text/csv", body: "person,gateway,name,cost\n" });
    }
    if (path === "/alerts" && method === "GET") {
      return route.fulfill({
        json: this.scenario.noAlertChannels ? { channels: [], alerts: [] } : this.alerts,
      });
    }
    if (path === "/people/search" && method === "POST") {
      const text = (body as { text: string }).text.toLowerCase();
      const known = JSON.stringify(this.people).toLowerCase().includes(text);
      return route.fulfill({ json: known ? this.people : NOTHING_FOUND });
    }
    if (path === "/people/export" && method === "POST") {
      return route.fulfill({
        json: { format: 1, ids: body },
        headers: { "Content-Disposition": 'attachment; filename="person-export-7.json"' },
      });
    }
    if (path === "/erasures" && method === "GET") return route.fulfill({ json: { erasures: this.erasures } });
    if (path === "/erasures" && method === "POST") return this.erase(route, body as EraseInput);
    const testMatch = /^\/alerts\/channels\/([^/]+)\/test$/.exec(path);
    if (testMatch && method === "POST") return this.testChannel(route, decodeURIComponent(testMatch[1]));
    if (path === "/focus") return this.export(route);
    if (path === "/focus/preview") return this.preview(route, url.searchParams);
    if (revoked && !keyMatch?.[2] && method === "GET") return route.fulfill({ json: this.detail(revoked) });
    if (keyMatch && !key) return error(route, 404, "not_found", `There is no key named ${name}.`);
    if (key && !keyMatch?.[2] && method === "GET") {
      return route.fulfill({ json: this.detail(key), headers: { ETag: this.etag(key.name) } });
    }
    if (key && !keyMatch?.[2] && method === "PATCH") {
      return this.update(route, key, body as KeyPatch, request.headers()["if-match"] ?? "");
    }
    if (key && keyMatch?.[2] === "rotate" && method === "POST") return this.rotate(route, key, body);
    if (key && keyMatch?.[2] === "revoke-previous" && method === "POST") {
      return this.revokePrevious(route, key, body, request.headers()["if-match"] ?? "");
    }
    if (key && keyMatch?.[2] === "revoke" && method === "POST") return this.revoke(route, key, body);
    if (key && keyMatch?.[2] === "owner/unbind" && method === "POST") {
      return this.unbindOwner(route, key, body, request.headers()["if-match"] ?? "");
    }
    return error(route, 404, "not_found", "No such route.");
  }

  private erase(route: Route, input: EraseInput) {
    const preview: ErasurePreview = {
      ...PREVIEW,
      unknown: { journal_ids: [], sign_ins: [], emails: [] },
      names: namedIds(input),
      ...this.erasurePreview,
    };
    if (input.preview) return route.fulfill({ json: preview });
    if (preview.blocked.length) return error(route, 409, "blocked", "The person owns a key that still works.");
    const erasure: Erasure = {
      id: this.erasures.length + 1,
      created: this.data.now,
      by: { name: "admin1", subject: "0b6f3c1e-admin1" },
      reason: input.reason ?? "",
      state: "open",
      actions: input.actions,
      counts: {},
      left: {},
      passes: 0,
      first_pass_at: null,
      last_pass_at: null,
      next_pass_at: this.data.now,
      done_at: null,
      errors: {},
    };
    this.erasures.unshift(erasure);
    return route.fulfill({ status: 202, json: { erasure: { ...erasure, erased_id: ERASED_ID } } });
  }

  private myUsage(route: Route, q: URLSearchParams) {
    if (this.scenario.journalDown) return error(route, 503, "unavailable", "Your usage cannot be read right now.");
    const usage = this.data.myUsage(q.get("month") ?? "");
    if (!usage) {
      return error(
        route,
        400,
        "invalid_request",
        "month must be YYYY-MM, the current month or one of the 13 before it",
      );
    }
    if (this.scenario.noPersonId) {
      return route.fulfill({
        json: {
          ...usage,
          spend: "0.00",
          calls: 0,
          unpriced_calls: 0,
          tokens_in: 0,
          tokens_out: 0,
          by_model: [],
          by_day: [],
          budgets: [],
          person_id_missing: true,
        },
      });
    }
    if (this.scenario.budgetsDown && usage.month === this.data.now.slice(0, 7)) {
      return route.fulfill({ json: { ...usage, budgets: [], budgets_unavailable: true } });
    }
    return route.fulfill({ json: { ...usage, budgets: this.afterTierChange(usage.budgets) } });
  }

  private afterTierChange(list: Budget[]): Budget[] {
    if (!this.scenario.tierChanged) return list;
    return list.map((b) => ({ ...b, used: "31.50", remaining: "0.00", percent: 126, used_up: true, carried: "30.00" }));
  }

  private owns(me: Me, k: Key): boolean {
    const plain = (v: string) => v.replace(/^\//, "").toLowerCase();
    const groups = (this.data.memberships[me.name] ?? []).map(plain);
    return (
      (k.owner?.kind === "person" && !k.owner.ambiguous_since && k.owner.email === me.contact?.email) ||
      (k.owner?.kind === "group" && groups.includes(plain(k.owner.group || k.owner.email || "")))
    );
  }

  private mine(k: Key): MyKey {
    const now = Date.parse(this.data.now);
    const newest = Math.max(...k.generations.map((g) => g.generation));
    const previous = k.generations
      .filter((g) => g.generation !== newest && Date.parse(g.expires) > now)
      .map((g) => g.expires)
      .sort()
      .at(-1);
    return {
      gateway: this.gatewayName,
      name: k.name,
      status: k.status,
      owner: k.owner ?? { kind: "person" },
      purpose: k.purpose ?? "",
      cost_center: k.cost_center ?? "",
      models: k.models,
      monthly_budget: k.monthly_budget ?? null,
      budget_mode: k.budget_mode,
      spend_month: k.spend_month,
      calls_month: k.spend_month === null ? null : this.data.usage(k).calls,
      used_percent: k.used_percent,
      last_call: k.last_call ?? null,
      expires: k.expires ?? null,
      rotation_due: k.rotation_due ?? false,
      rotation_due_at: k.rotation_due_at ?? null,
      managed: k.managed,
      alerts: k.alerts ?? null,
      previous_expires: k.managed ? (previous ?? null) : null,
      resource_version: k.managed ? this.etag(k.name).replaceAll('"', "") : "",
    };
  }

  private myKeys(me: Me): MyKey[] {
    return [...this.keys.filter((k) => this.owns(me, k)).map((k) => this.mine(k)), ...(this.staging?.myKeys(me) ?? [])];
  }

  private channels(): string[] {
    return this.scenario.noAlertChannels ? [] : (this.data.limits.alert_channels ?? []);
  }

  private myGateways(): MyGateway[] {
    const own: MyGateway = {
      name: this.gatewayName,
      base_url: this.data.gateway.base_url ?? undefined,
      rotation_overlaps: this.data.limits.rotation_overlaps,
      alert_channels: this.channels(),
      budgets: this.gatewayName === "default",
    };
    return [own, ...(this.staging?.myGateways() ?? [])];
  }

  private openRequest(route: Route, me: Me, gateway: string, input: NewBudgetRequest) {
    if (gateway !== "default")
      return error(route, 404, "budgets_off", "The portal does not control the budgets of this gateway.");
    const same = (t: RaiseTarget) => JSON.stringify([t.kind, t.key, t.dimension, t.values]);
    const wanted = same(input.target);
    if (this.requests.some((r) => r.state === "open" && r.requester.name === me.name && same(r.target) === wanted)) {
      return error(route, 409, "conflict", "You already have an open request for this budget this month.");
    }
    const target: RaiseTarget =
      input.target.kind === "key"
        ? input.target
        : {
            ...input.target,
            entries: this.data.myUsage("")?.budgets.find((b) => b.dimension === input.target.dimension)?.entries,
          };
    const created: BudgetRequest = {
      id: Math.max(0, ...this.requests.map((r) => r.id)) + 1,
      gateway,
      month: this.data.now.slice(0, 7),
      created: this.data.now,
      requester: { name: me.name },
      target,
      amount: input.amount,
      reason: input.reason,
      state: "open",
      pending: false,
      decided_at: null,
      decided_by: null,
      decision: "",
      granted: null,
      raise: null,
    };
    this.requests.unshift(created);
    return route.fulfill({ status: 201, json: { request: created } });
  }

  private decline(route: Route, id: number, input: { reason: string }) {
    const r = this.requests.find((x) => x.id === id);
    if (!r) return error(route, 404, "not_found", "no such request");
    if (r.state !== "open") return error(route, 409, "conflict", "the request was granted or declined");
    Object.assign(r, {
      state: "declined",
      decided_at: this.data.now,
      decided_by: { name: "admin1" },
      decision: input.reason,
    });
    return route.fulfill({ json: { request: r } });
  }

  private raise(route: Route, input: NewRaise) {
    const r = input.request_id === undefined ? undefined : this.requests.find((x) => x.id === input.request_id);
    if (input.request_id !== undefined && !r) return error(route, 404, "not_found", "no such request");
    const target = r?.target ?? input.target;
    if (!target) return error(route, 400, "invalid", "a raise names its target or the request it grants");
    if (this.scenario.creditUnknown) {
      return error(
        route,
        502,
        "credit_unknown",
        "The credit was sent, but the rate limit service did not answer; it may or may not have been taken.",
      );
    }
    const counter = "25.00";
    const requested = input.amount ?? r?.amount ?? "0";
    const capped = compareAmounts(requested, counter) > 0;
    const amount = capped ? counter : requested;
    const raise: BudgetRaise = {
      id: 1,
      gateway: this.gatewayName,
      month: this.data.now.slice(0, 7),
      created: this.data.now,
      actor: { name: "admin1" },
      target,
      requested,
      amount,
      counter,
      capped,
      reason: input.reason,
      request_id: r?.id ?? null,
      state: "applied",
      remaining: amount,
      used_up: false,
      done_at: this.data.now,
    };
    if (r)
      Object.assign(r, {
        state: "granted",
        granted: amount,
        decided_at: this.data.now,
        decided_by: { name: "admin1" },
        raise,
      });
    return route.fulfill({ status: 201, json: { raise } });
  }

  ownerAction(route: Route, me: Me, name: string, action: string, body: unknown, ifMatch: string) {
    const key = this.keys.find((k) => k.name === name && this.owns(me, k));
    if (!key?.managed) return error(route, 404, "not_found", "no such key");
    if (!key.expires || Date.parse(key.expires) <= Date.parse(this.data.now)) {
      return error(route, 409, "conflict", "the key has expired");
    }
    const mine = {
      fulfill: (o: { status?: number; json?: { key?: Key }; headers?: Record<string, string> }) =>
        route.fulfill({ ...o, json: o.json?.key ? { ...o.json, key: this.mine(o.json.key) } : o.json }),
    } as unknown as Route;
    this.acting = me.name;
    try {
      if (action === "rotate") return this.rotate(mine, key, body);
      if (action === "revoke-previous") return this.revokePrevious(mine, key, body, ifMatch);
      if (action === "revoke") return this.revoke(mine, key, body);
      const { alerts, reason } = body as { alerts: { channel: string }; reason: string };
      if (alerts.channel && !this.channels().includes(alerts.channel)) {
        return error(route, 400, "invalid", `alerts.channel "${alerts.channel}" is not offered`);
      }
      const thresholds = key.alerts?.budget_thresholds;
      const next = alerts.channel
        ? { channel: alerts.channel, ...(thresholds ? { budget_thresholds: thresholds } : {}) }
        : { channel: "" };
      return this.update(mine, key, { alerts: next, reason }, ifMatch);
    } finally {
      this.acting = null;
    }
  }

  private testChannel(route: Route, name: string) {
    if (!this.alerts.channels.some((c) => c.name === name)) {
      return error(route, 404, "unknown_channel", "no such channel");
    }
    const failed = name === "billing";
    const alert: AlertEntry = {
      id: Math.max(0, ...this.alerts.alerts.map((a) => a.id)) + 1,
      rule: "test",
      gateway: null,
      key: null,
      model: null,
      real_model: null,
      budget: null,
      value: null,
      request_id: null,
      threshold: null,
      month: this.data.now.slice(0, 7),
      channel: name,
      status: failed ? "failed" : "sent",
      attempts: 1,
      error: failed ? "the channel answered 400: Invalid webhook request" : null,
      message: `Test message from the Portal for agentgateway to the channel ${name}.`,
      first_at: this.data.now,
      last_at: this.data.now,
    };
    this.alerts.alerts.unshift(alert);
    return route.fulfill({ json: { alert } });
  }

  private async export(route: Route) {
    if (this.exportsRunning >= MAX_EXPORTS) {
      return route.fulfill({
        status: 429,
        headers: { "Retry-After": "60" },
        json: { error: { code: "busy", message: "Other exports are running. Try again in a minute." } },
      });
    }
    this.exportsRunning++;
    try {
      await this.exportGate;
      return await route.fulfill({ contentType: "text/csv; charset=utf-8", body: this.data.focusCsv });
    } finally {
      this.exportsRunning--;
    }
  }

  private preview(route: Route, q: URLSearchParams) {
    const tag = (row: FocusRecord, key: string) => (row.Tags as Record<string, string>)[`agentgateway/${key}`];
    const rows = this.data.focusRows
      .filter(
        (row) =>
          (!q.get("caller_kind") || tag(row, "caller_kind") === q.get("caller_kind")) &&
          (!q.get("cost_center") || tag(row, "cost_center") === q.get("cost_center")) &&
          (!q.get("gateway") || tag(row, "gateway") === q.get("gateway")) &&
          [...q.entries()]
            .filter(([k]) => k.startsWith("metadata."))
            .every(([k, v]) => tag(row, k.slice("metadata.".length)) === v),
      )
      .slice(0, Number(q.get("limit") ?? 10));
    return route.fulfill({ json: { version: q.get("version") ?? "1.5", rows } });
  }

  private callList(route: Route, q: URLSearchParams) {
    if (this.scenario.callsDown) return error(route, 503, "unavailable", "The journal cannot be read right now.");
    const to = q.get("to") ?? this.data.now;
    const from = q.get("from") ?? new Date(Date.parse(to) - 86_400_000).toISOString();
    const matches = (c: Call) =>
      Date.parse(c.time) >= Date.parse(from) &&
      Date.parse(c.time) < Date.parse(to) &&
      (!q.get("caller_kind") || c.caller_kind === q.get("caller_kind")) &&
      (!q.get("caller") || c.caller === q.get("caller")) &&
      (!q.get("cost_center") || c.cost_center === q.get("cost_center")) &&
      (!q.get("model") || c.model === q.get("model")) &&
      (!q.get("client") || c.client === q.get("client")) &&
      (!q.get("gateway") || c.gateway === q.get("gateway")) &&
      [...q.entries()]
        .filter(([k]) => k.startsWith("metadata."))
        .every(([k, v]) => c.metadata?.[k.slice("metadata.".length)] === v) &&
      (q.get("unpriced") !== "true" || c.unpriced);
    const all = this.data
      .calls()
      .filter(matches)
      .sort((a, b) => b.time.localeCompare(a.time) || b.request_id.localeCompare(a.request_id));
    if (q.get("dir") === "asc") all.reverse();
    const start = q.get("cursor") ? Number(atob(q.get("cursor") ?? "")) : 0;
    const limit = Number(q.get("limit") ?? 50);
    const page = all.slice(start, start + limit);
    const next = start + limit < all.length ? btoa(String(start + limit)) : null;
    const now = new Date(this.data.now);
    const kept_from = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() - 1, 1)).toISOString();
    return route.fulfill({ json: { from, to, kept_from, calls: page, next_cursor: next } });
  }

  private usageTable(route: Route, q: URLSearchParams) {
    if (this.scenario.usageDown) return error(route, 503, "unavailable", "The journal cannot be read right now.");
    const by = (q.get("by") ?? "person") as UsageBy;
    const to = q.get("to") ?? this.data.now.slice(0, 7);
    const from = q.get("from") ?? to;
    const shift = (month: string, n: number) => {
      const [y, m] = month.split("-").map(Number);
      const d = new Date(Date.UTC(y, m - 1 + n, 1));
      return `${d.getUTCFullYear()}-${String(d.getUTCMonth() + 1).padStart(2, "0")}`;
    };
    const [fy, fm] = from.split("-").map(Number);
    const [ty, tm] = to.split("-").map(Number);
    const n = (ty - fy) * 12 + tm - fm + 1;
    const previous = { from: shift(from, -n), to: shift(from, -1) };
    const kind = (
      { person: "person", machine: "machine", key: "virtual_key", agent: "agent" } as Record<string, string>
    )[by];
    const sums = this.data.monthly();
    const callerKind = q.get("caller_kind") ?? "";
    const caller = q.get("caller") ?? "";
    const owner = by === "key" && callerKind === "person" ? caller : "";
    const ownerName = sums.find((s) => s.caller === owner && s.name)?.name?.toLowerCase() ?? "";
    const owned = this.keys
      .filter(
        (k) =>
          (k.owner?.kind === "subject" && k.owner.subject === owner) ||
          (k.owner?.kind === "person" && ownerName && k.owner.email?.toLowerCase() === ownerName),
      )
      .map((k) => k.name);
    const idOf = (s: MonthlySum) => (by === "cost_center" ? s.cost_center : by === "model" ? s.model : s.caller);
    const gatewayOf = (s: MonthlySum) => (by === "key" ? s.gateway : null);
    const keep = (s: MonthlySum) =>
      (!kind || s.caller_kind === kind) &&
      (!q.get("gateway") || s.gateway === q.get("gateway")) &&
      (!q.get("cost_center") || s.cost_center === q.get("cost_center")) &&
      (q.get("without_cost_center") !== "true" || s.cost_center === "") &&
      (owner
        ? s.caller_kind === "virtual_key" && owned.includes(s.caller)
        : (!callerKind || s.caller_kind === callerKind) && (!caller || s.caller === caller));
    const within = (s: MonthlySum, a: string, b: string) => s.month >= a && s.month <= b;
    const groups = new Map<string, MonthlySum[]>();
    for (const s of sums.filter((s) => keep(s) && within(s, from, to))) {
      const k = `${gatewayOf(s) ?? ""}/${idOf(s)}`;
      groups.set(k, [...(groups.get(k) ?? []), s]);
    }
    const search = (q.get("q") ?? "").toLowerCase();
    const single = from === to;
    const current = single && to === this.data.now.slice(0, 7);
    const down = this.scenario.budgetsDown === true;
    let rows: UsageRow[] = [...groups.values()].map((list) => {
      const first = list[0];
      const id = idOf(first);
      const gateway = gatewayOf(first);
      const cost = sumAmounts(list.map((s) => s.cost));
      const before = sums.filter(
        (s) => keep(s) && within(s, previous.from, previous.to) && idOf(s) === id && gatewayOf(s) === gateway,
      );
      const byModel = new Map<string, string>();
      for (const s of list) byModel.set(s.model, sumAmounts([byModel.get(s.model) ?? "0", s.cost]));
      const top = [...byModel.entries()].sort((a, b) => Number(b[1]) - Number(a[1]) || a[0].localeCompare(b[0]))[0][0];
      const named = list.filter((s) => s.name).sort((a, b) => (b.last_call ?? "").localeCompare(a.last_call ?? ""));
      const lasts = list.map((s) => s.last_call).filter((t): t is string => t !== null);
      const key = by === "key" && single ? this.keys.find((k) => k.name === id && k.monthly_budget) : undefined;
      return {
        id,
        gateway,
        name: by === "person" || by === "machine" ? (named[0]?.name ?? null) : null,
        cost,
        tokens: list.reduce((t, s) => t + s.tokens, 0),
        requests: list.reduce((t, s) => t + s.requests, 0),
        previous_cost: sumAmounts(["0", ...before.map((s) => s.cost)]),
        top_model: by === "model" ? null : top,
        last_call: lasts.length ? (lasts.sort().at(-1) ?? null) : null,
        budgets:
          current && !down && (by === "person" || by === "machine")
            ? this.data.personBudgets(id)
            : current && !down && by === "model"
              ? (this.data.modelBudgets?.(id) ?? [])
              : [],
        budget: key?.monthly_budget
          ? {
              used: cost,
              limit: key.monthly_budget,
              percent: Math.round((Number(cost) / Number(key.monthly_budget)) * 100),
            }
          : null,
      };
    });
    if (search) {
      rows = rows.filter((r) => r.id.toLowerCase().includes(search) || (r.name ?? "").toLowerCase().includes(search));
    }
    const measure = q.get("sort") ?? "cost";
    const value = (r: UsageRow) =>
      measure === "tokens" ? r.tokens : measure === "requests" ? r.requests : Number(r.cost);
    const sign = q.get("dir") === "asc" ? 1 : -1;
    rows.sort((a, b) => sign * (value(a) - value(b)) || a.id.localeCompare(b.id));
    const start = q.get("cursor") ? Number(atob(q.get("cursor") ?? "")) : 0;
    const limit = Number(q.get("limit") ?? 50);
    const page = rows.slice(start, start + limit);
    const opened = (callerKind === "person" || callerKind === "machine") && caller !== "";
    const costCentre = sums
      .filter((s) => s.caller_kind === callerKind && s.caller === caller && s.month === to)
      .sort((a, b) => (b.last_call ?? "").localeCompare(a.last_call ?? ""))[0]?.cost_center;
    return route.fulfill({
      json: {
        by,
        from,
        to,
        previous_from: previous.from,
        previous_to: previous.to,
        total: {
          rows: rows.length,
          cost: sumAmounts(["0", ...rows.map((r) => r.cost)]),
          tokens: rows.reduce((t, r) => t + r.tokens, 0),
          requests: rows.reduce((t, r) => t + r.requests, 0),
        },
        rows: page,
        next_cursor: start + limit < rows.length ? btoa(String(start + limit)) : null,
        organisation: current && !down ? this.data.organisation : [],
        budgets: current && !down && opened ? this.afterTierChange(this.data.personBudgets(caller)) : [],
        shared_budgets:
          current && !down && opened && costCentre ? (this.data.costCentreBudgets?.(costCentre) ?? []) : [],
        budgets_unavailable: current && down,
      } satisfies UsageTable,
    });
  }

  private create(route: Route, input: NewKey) {
    if (this.keys.some((k) => k.name === input.name) || this.revisions.some((r) => r.name === input.name)) {
      return error(route, 409, "name_taken", `The name ${input.name} is taken.`);
    }
    const key: Key = {
      name: input.name,
      status: "active",
      owner: input.owner ?? this.data.admin.contact ?? null,
      metadata: input.metadata ?? {},
      alerts: input.alerts?.channel ? input.alerts : null,
      cost_center: input.cost_center,
      models: input.models,
      monthly_budget: input.monthly_budget,
      budget_mode: input.budget_mode,
      throttle_requests_per_minute: input.throttle_requests_per_minute ?? null,
      budget_warning: null,
      requests_per_minute: input.requests_per_minute ?? null,
      tokens_per_minute: input.tokens_per_minute ?? null,
      expires: `${input.expires}T00:00:00Z`,
      ...this.rotation(input.rotation_interval_days ?? 0, this.data.now),
      generations: [{ generation: 1, expires: `${input.expires}T00:00:00Z`, secret: `vk-${input.name}-1` }],
      spend_month: "0.00",
      used_percent: 0,
      last_call: null,
      managed: true,
      purpose: input.purpose,
      issued: this.data.now,
      created_by: this.data.admin.name,
      resource_version: "5001",
    };
    this.keys.push(key);
    this.versions.set(key.name, 1);
    this.revise(key.name, {
      action: "created",
      result: "done",
      change: { after: { models: key.models, monthly_budget: key.monthly_budget, expires: key.expires } },
      reason: "",
    });
    const issued: Issued = { key, secret: this.data.newKey };
    return route.fulfill({ status: 201, json: issued, headers: { "Cache-Control": "no-store" } });
  }

  private update(route: Route, key: Key, patch: KeyPatch, ifMatch: string) {
    if (this.scenario.changedByOthers) {
      key.monthly_budget = "25.00";
      this.bump(key.name);
      this.scenario.changedByOthers = false;
    }
    if (ifMatch !== this.etag(key.name)) {
      return error(route, 409, "conflict", "The key was changed since it was read.");
    }
    const before = { monthly_budget: key.monthly_budget, models: key.models, budget_mode: key.budget_mode };
    if (patch.monthly_budget) key.monthly_budget = patch.monthly_budget;
    if (patch.budget_mode) key.budget_mode = patch.budget_mode;
    if (patch.throttle_requests_per_minute) key.throttle_requests_per_minute = patch.throttle_requests_per_minute;
    if (key.budget_mode !== "throttle") key.throttle_requests_per_minute = null;
    if (patch.models) key.models = patch.models;
    if (patch.purpose !== undefined) key.purpose = patch.purpose;
    if (patch.cost_center) key.cost_center = patch.cost_center;
    if (patch.expires) key.expires = `${patch.expires}T00:00:00Z`;
    if (patch.owner) key.owner = patch.owner;
    if (patch.metadata) key.metadata = patch.metadata;
    if (patch.alerts) key.alerts = patch.alerts.channel ? patch.alerts : null;
    if (patch.limits) {
      key.requests_per_minute = patch.limits.requests_per_minute;
      key.tokens_per_minute = patch.limits.tokens_per_minute;
    }
    if (patch.rotation_interval_days !== undefined) {
      Object.assign(key, this.rotation(patch.rotation_interval_days, key.issued ?? this.data.now));
    }
    this.bump(key.name);
    this.revise(key.name, {
      action: "updated",
      result: "done",
      change: {
        before,
        after: {
          monthly_budget: key.monthly_budget,
          models: key.models,
          budget_mode: key.budget_mode,
          throttle_requests_per_minute: key.throttle_requests_per_minute,
        },
      },
      reason: patch.reason,
    });
    const updated: Updated = { key };
    return route.fulfill({ json: updated, headers: { ETag: this.etag(key.name) } });
  }

  private rotation(days: number, issued: string): Partial<Key> {
    if (!days) return { rotation_interval_days: null, rotation_due_at: null, rotation_due: false };
    const due = new Date(Date.parse(issued) + days * 86_400_000).toISOString();
    return { rotation_interval_days: days, rotation_due_at: due, rotation_due: due <= this.data.now };
  }

  private rotate(route: Route, key: Key, body: unknown) {
    const { overlap_days } = body as { overlap_days: number; reason: string };
    const current = Math.max(...key.generations.map((g) => g.generation));
    const oldExpires = new Date(Date.parse(this.data.now) + overlap_days * 86_400_000).toISOString();
    key.generations = [
      ...(overlap_days ? [{ generation: current, expires: oldExpires, secret: `vk-${key.name}-${current}` }] : []),
      { generation: current + 1, expires: key.expires ?? oldExpires, secret: `vk-${key.name}-${current + 1}` },
    ];
    key.status = overlap_days ? "rotating" : key.status;
    key.issued = this.data.now;
    Object.assign(key, this.rotation(key.rotation_interval_days ?? 0, this.data.now));
    this.bump(key.name);
    this.revise(key.name, {
      action: "rotated",
      result: "done",
      change: { before: { generation: current }, after: { generation: current + 1, old_key_expires: oldExpires } },
      reason: (body as { reason: string }).reason,
    });
    const issued: Issued = { key, secret: this.data.rotatedKey };
    return route.fulfill({ json: issued, headers: { "Cache-Control": "no-store" } });
  }

  private revokePrevious(route: Route, key: Key, body: unknown, ifMatch: string) {
    if (this.scenario.changedByOthers) {
      this.bump(key.name);
      this.scenario.changedByOthers = false;
    }
    if (ifMatch !== this.etag(key.name)) {
      return error(route, 409, "conflict", "the key was changed by someone else");
    }
    const now = Date.parse(this.data.now);
    const current = Math.max(...key.generations.map((g) => g.generation));
    const older = key.generations.filter((g) => g.generation < current && Date.parse(g.expires) > now);
    if (!older.length) return error(route, 409, "conflict", "the key has no previous key that still works");
    const until = older
      .map((g) => g.expires)
      .sort()
      .at(-1);
    for (const g of older) g.expires = this.data.now;
    if (key.status === "rotating") key.status = "active";
    this.revise(key.name, {
      action: "previous_revoked",
      result: "done",
      change: {
        before: { generation: current, old_key_expires: until },
        after: { generation: current, old_key_expires: this.data.now },
      },
      reason: (body as { reason: string }).reason,
    });
    const updated: Updated = { key };
    return route.fulfill({ json: updated, headers: { ETag: this.etag(key.name) } });
  }

  private unbindOwner(route: Route, key: Key, body: unknown, ifMatch: string) {
    if (this.scenario.changedByOthers) {
      this.bump(key.name);
      this.scenario.changedByOthers = false;
    }
    if (ifMatch !== this.etag(key.name)) {
      return error(route, 409, "conflict", "the key was changed by someone else");
    }
    const owner = key.owner;
    if (owner?.kind !== "person" || !owner.subject) {
      return error(route, 409, "conflict", "the owner is not bound to a sign-in");
    }
    const unbound = { kind: owner.kind, email: owner.email, ...(owner.name ? { name: owner.name } : {}) };
    key.owner = unbound;
    this.bump(key.name);
    this.revise(key.name, {
      action: "owner_unbound",
      result: "done",
      change: { before: { owner }, after: { owner: unbound } },
      reason: (body as { reason: string }).reason,
    });
    const updated: Updated = { key };
    return route.fulfill({ json: updated, headers: { ETag: this.etag(key.name) } });
  }

  private revoke(route: Route, key: Key, body: unknown) {
    const { confirm_name, reason } = body as { confirm_name: string; reason: string };
    if (confirm_name !== key.name) {
      return error(route, 400, "invalid", "confirm_name must repeat the name of the key");
    }
    const current = Math.max(...key.generations.map((g) => g.generation));
    this.keys = this.keys.filter((k) => k !== key);
    this.revoked.push({
      ...key,
      status: "revoked",
      generations: [],
      resource_version: "",
      revoked_at: this.data.now,
    });
    this.revise(key.name, { action: "revoked", result: "done", change: { before: { generation: current } }, reason });
    const revoked: Revoked = { name: key.name, revoked: true };
    return route.fulfill({ json: revoked });
  }

  private audit(q: URLSearchParams): AuditRow[] {
    const month = q.get("month") ?? "";
    const kind = q.get("kind") ?? "";
    const keys: Revision[] = kind && kind !== "key" ? [] : this.revisions.map((r) => ({ ...r, kind: "key" as const }));
    const amounts: AuditRow[] =
      kind === "key" || q.get("key") ? [] : this.amountRevisions.filter((r) => !kind || r.kind === kind);
    const named = keys.filter((r) => !q.get("key") || r.name.includes(q.get("key") ?? ""));
    return [...named, ...amounts]
      .filter(
        (r) =>
          r.time.startsWith(month) &&
          (!q.get("action") || r.action === q.get("action")) &&
          (!q.get("actor") || r.actor === q.get("actor")),
      )
      .sort((a, b) => b.time.localeCompare(a.time));
  }

  private setAmount(route: Route, change: AmountChange) {
    if (!change.reason?.trim()) return error(route, 400, "invalid", "reason is required");
    if (!this.budgetPage.portal_managed) return error(route, 409, "read_only", "amounts are set in Git only");
    const same = (a: { dimension: string; values: string[] }) =>
      a.dimension === change.dimension && a.values.join("/") === change.values.join("/");
    const portal = this.budgetPage.amounts.find((a) => same(a) && a.source === "portal");
    const git = this.budgetPage.amounts.find((a) => same(a) && a.source === "default");
    if ((portal?.amount ?? null) !== change.seen) {
      return error(route, 409, "conflict", "the amount was changed by someone else; reload it");
    }
    const rest = this.budgetPage.amounts.filter((a) => !same(a));
    const next = [...rest];
    if (change.amount !== null) {
      next.push({
        dimension: change.dimension,
        values: change.values,
        amount: change.amount,
        source: "portal",
        git_amount: git?.amount ?? portal?.git_amount ?? null,
        state: "saved",
        confirmed_at: null,
        used: null,
      });
    } else if (git || portal?.git_amount) {
      next.push({
        dimension: change.dimension,
        values: change.values,
        amount: git?.amount ?? portal?.git_amount ?? "0",
        source: "default",
        git_amount: null,
        state: "active",
        confirmed_at: this.data.now,
        used: null,
      });
    }
    this.budgetPage = { ...this.budgetPage, amounts: next };
    this.amountRevisions.push({
      kind: "amount",
      time: this.data.now,
      actor: this.acting ?? this.data.admin.name,
      action: change.amount === null ? "amount_removed" : "amount_set",
      result: "done",
      reason: change.reason,
      budget: {
        dimension: change.dimension,
        values: change.values,
        month: this.data.now.slice(0, 7),
        amount: change.amount,
        previous_amount: portal?.amount ?? null,
      },
    });
    return route.fulfill({
      json: { dimension: change.dimension, values: change.values, amount: change.amount, state: "saved" },
    });
  }
}
