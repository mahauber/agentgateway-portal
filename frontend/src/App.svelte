<script lang="ts">
  import { untrack } from "svelte";
  import Header from "./components/Header.svelte";
  import Status from "./components/Status.svelte";
  import { api } from "./lib/api";
  import { Resource } from "./lib/resource.svelte";
  import { interceptLinks, router } from "./lib/router.svelte";
  import { matchRoute, navSection, TITLES } from "./lib/routes";
  import type { Me } from "./lib/types";
  import Audit from "./pages/Audit.svelte";
  import Costs from "./pages/Costs.svelte";
  import KeyDetail from "./pages/KeyDetail.svelte";
  import KeyList from "./pages/KeyList.svelte";
  import NotAllowed from "./pages/NotAllowed.svelte";
  import NotFound from "./pages/NotFound.svelte";

  const me = new Resource<Me>();
  me.load(() => api.me());

  const route = $derived(matchRoute(router.path));
  const section = $derived(navSection(route));
  const title = $derived(me.data && !me.data.admin ? "Admins only" : TITLES[route.page]);
  let main: HTMLElement | undefined = $state();
  let firstPath = true;

  $effect(() => {
    document.title = `${route.page === "key" ? route.name : title} · agentgateway portal`;
  });

  $effect(() => {
    router.path;
    if (firstPath) {
      firstPath = false;
      return;
    }
    untrack(() => main?.focus());
  });
</script>

<svelte:document onclick={interceptLinks} />

<a class="skip" href="#main">Skip to content</a>
<Header me={me.data} {section} title={TITLES[section as keyof typeof TITLES] ?? title} />
<main id="main" class="main" tabindex="-1" bind:this={main}>
  {#if !me.data}
    <Status loading={me.loading} error={me.status === 401 ? "" : me.error} hasData={false} what="Your account" />
  {:else if !me.data.admin}
    <NotAllowed name={me.data.name} />
  {:else}
    {#key router.path}
      {#if route.page === "keys"}
        <KeyList />
      {:else if route.page === "key"}
        <KeyDetail name={route.name} />
      {:else if route.page === "audit"}
        <Audit />
      {:else if route.page === "costs"}
        <Costs />
      {:else}
        <NotFound />
      {/if}
    {/key}
  {/if}
</main>

<style>
  .skip {
    position: absolute;
    left: 16px;
    top: -60px;
    padding: 10px 14px;
    background: var(--surface);
    border: 1px solid var(--control);
    border-radius: 6px;
    z-index: 1;
  }

  .skip:focus {
    top: 8px;
  }
</style>
