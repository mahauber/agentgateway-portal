<script lang="ts">
  import { untrack } from "svelte";
  import Header from "./components/Header.svelte";
  import Sidebar from "./components/Sidebar.svelte";
  import Status from "./components/Status.svelte";
  import { accessOf } from "./lib/access";
  import { api } from "./lib/api";
  import { gateways } from "./lib/gateways.svelte";
  import { setCurrency } from "./lib/money";
  import { Resource } from "./lib/resource.svelte";
  import { interceptLinks, router } from "./lib/router.svelte";
  import { documentTitle, matchRoute, navSection, PRODUCT, TITLES, visiblePage } from "./lib/routes";
  import type { Theme } from "./lib/theme";
  import type { Me } from "./lib/types";
  import Alerts from "./pages/Alerts.svelte";
  import Audit from "./pages/Audit.svelte";
  import Budgets from "./pages/Budgets.svelte";
  import Calls from "./pages/Calls.svelte";
  import Costs from "./pages/Costs.svelte";
  import KeyDetail from "./pages/KeyDetail.svelte";
  import KeyList from "./pages/KeyList.svelte";
  import Models from "./pages/Models.svelte";
  import MyUsage from "./pages/MyUsage.svelte";
  import NotAllowed from "./pages/NotAllowed.svelte";
  import NotFound from "./pages/NotFound.svelte";
  import PersonalData from "./pages/PersonalData.svelte";
  import Usage from "./pages/Usage.svelte";

  let { theme }: { theme: Theme } = $props();

  const me = new Resource<Me>();
  me.load(() =>
    api.me().then((m) => {
      setCurrency(m.currency);
      return m;
    }),
  );

  const route = $derived(matchRoute(router.path));
  const access = $derived(accessOf(me.data ?? { admin: false, roles: [] }));
  const page = $derived(visiblePage(route, access));
  const view = $derived(
    page === "costs" ||
      page === "calls" ||
      page === "alerts" ||
      page === "personalData" ||
      page === "myUsage" ||
      page === "usage"
      ? router.path
      : `${router.path}?${gateways.selected}`,
  );
  const section = $derived(page === "myUsage" ? "myUsage" : navSection(route));
  const title = $derived(page === "notAllowed" ? "No access" : TITLES[page]);
  let main: HTMLElement | undefined = $state();
  let firstPath = true;
  let gatewaysLoaded = false;

  $effect(() => {
    document.title = documentTitle(route.page === "key" ? route.name : title);
  });

  $effect(() => {
    if (access.gateways && !gatewaysLoaded) {
      gatewaysLoaded = true;
      untrack(() => gateways.load());
    }
  });

  $effect(() => {
    view;
    if (firstPath) {
      firstPath = false;
      return;
    }
    untrack(() => main?.focus());
  });
</script>

<svelte:document onclick={interceptLinks} />

<a class="skip" href="#main">Skip to content</a>
<Header me={me.data} roles={access.roles} title={TITLES[section as keyof typeof TITLES] ?? title} />
<div class="shell">
  {#if me.data}<Sidebar {section} page={route.page} {theme} {access} />{/if}
  <div class="content">
    <main id="main" class="main" tabindex="-1" bind:this={main}>
      {#if !me.data}
        <Status loading={me.loading} error={me.status === 401 ? "" : me.error} hasData={false} what="Your account" />
      {:else if page === "notAllowed"}
        <NotAllowed name={me.data.name} />
      {:else}
        {#key view}
          {#if page === "myUsage"}
            <MyUsage me={me.data} {access} />
          {:else if route.page === "keys"}
            <KeyList {access} />
          {:else if route.page === "key"}
            <KeyDetail name={route.name} {access} />
          {:else if route.page === "budgets"}
            <Budgets {access} />
          {:else if route.page === "models"}
            <Models />
          {:else if route.page === "calls"}
            <Calls />
          {:else if route.page === "audit"}
            <Audit />
          {:else if route.page === "costs"}
            <Costs {access} />
          {:else if route.page === "alerts"}
            <Alerts {access} />
          {:else if route.page === "personalData"}
            <PersonalData {access} />
          {:else if route.page === "usage"}
            <Usage {access} />
          {:else}
            <NotFound />
          {/if}
        {/key}
      {/if}
    </main>
    <footer class="foot">
      {PRODUCT} is not affiliated with or endorsed by the agentgateway or kagent projects. agentgateway™ is a trademark of
      LF Projects, LLC.
    </footer>
  </div>
</div>

<style>
  .skip {
    position: absolute;
    left: 16px;
    top: -60px;
    padding: 10px 14px;
    background: var(--surface);
    border: 1px solid var(--control);
    border-radius: var(--radius);
    z-index: 3;
  }

  .skip:focus {
    top: 8px;
  }

  .shell {
    flex: 1;
    display: flex;
  }

  .content {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
  }

  .foot {
    padding: 16px 24px;
    border-top: 1px solid var(--line);
    color: var(--muted);
    font-size: 12px;
  }

  @media (max-width: 560px) {
    .foot {
      padding: 16px 16px 96px;
    }
  }
</style>
