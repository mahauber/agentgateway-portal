<script lang="ts">
  import Activity from "@lucide/svelte/icons/activity";
  import Bell from "@lucide/svelte/icons/bell";
  import BookOpen from "@lucide/svelte/icons/book-open";
  import Boxes from "@lucide/svelte/icons/boxes";
  import ChartBar from "@lucide/svelte/icons/chart-bar";
  import Coins from "@lucide/svelte/icons/coins";
  import ExternalLink from "@lucide/svelte/icons/external-link";
  import KeyRound from "@lucide/svelte/icons/key-round";
  import Moon from "@lucide/svelte/icons/moon";
  import PanelLeftClose from "@lucide/svelte/icons/panel-left-close";
  import PanelLeftOpen from "@lucide/svelte/icons/panel-left-open";
  import ScrollText from "@lucide/svelte/icons/scroll-text";
  import Server from "@lucide/svelte/icons/server";
  import Sun from "@lucide/svelte/icons/sun";
  import UserRound from "@lucide/svelte/icons/user-round";
  import UserRoundSearch from "@lucide/svelte/icons/user-round-search";
  import Wallet from "@lucide/svelte/icons/wallet";
  import { type Component, untrack } from "svelte";
  import type { Access } from "../lib/access";
  import { switchTarget } from "../lib/gateways";
  import { gateways } from "../lib/gateways.svelte";
  import { type NavKey, visibleNav } from "../lib/nav";
  import { router } from "../lib/router.svelte";
  import type { Theme } from "../lib/theme";

  let { section, page, theme, access }: { section: string; page: string; theme: Theme; access: Access } = $props();

  const DOCS_URL = "https://mahauber.github.io/agentgateway-portal/";

  const icons: Record<NavKey, Component<{ size?: number }>> = {
    keys: KeyRound,
    budgets: Wallet,
    models: Boxes,
    usage: ChartBar,
    calls: Activity,
    costs: Coins,
    alerts: Bell,
    audit: ScrollText,
    personalData: UserRoundSearch,
    myUsage: UserRound,
  };
  const groups = $derived(visibleNav(access));

  const narrow = matchMedia("(max-width: 991.98px)");
  let collapsed = $state(narrow.matches);
  let mode = $state(untrack(() => theme.mode()));
  const switchTo = $derived(mode === "dark" ? "light" : "dark");

  $effect(() => {
    const follow = () => (collapsed = narrow.matches);
    narrow.addEventListener("change", follow);
    return () => narrow.removeEventListener("change", follow);
  });

  $effect(() => theme.subscribe((next) => (mode = next)));

  const costs = $derived(section === "costs" || section === "calls" || section === "usage");
  const defaultName = $derived(gateways.list.find((g) => g.default)?.name ?? "");
  const chosen = $derived(gateways.selected || (costs ? "" : defaultName));
  const gatewayTitle = $derived(costs && !gateways.selected ? "All gateways" : gateways.label);

  function choose(event: Event) {
    const next = (event.currentTarget as HTMLSelectElement).value;
    if (costs) router.update({ gateway: next });
    else router.go(switchTarget(page, router.path, gateways.list, next));
  }
</script>

<aside class="sider" class:collapsed>
  <div class="inner">
    {#if gateways.several}
      <div class="gateway">
        {#if collapsed}
          <button
            type="button"
            class="row"
            aria-label="Gateway {gatewayTitle}, expand the sidebar to switch"
            title="Gateway: {gatewayTitle}"
            onclick={() => (collapsed = false)}
          >
            <Server size={16} />
          </button>
        {:else}
          <label for="gateway-switch"><Server size={14} />Gateway</label>
          <select id="gateway-switch" class="input" value={chosen} onchange={choose}>
            {#if costs}<option value="">All gateways</option>{/if}
            {#each gateways.list as g (g.name)}
              <option value={g.name}>{g.display_name || g.name}</option>
            {/each}
          </select>
        {/if}
      </div>
    {/if}
    <nav aria-label="Main navigation">
      {#each groups as group, index (group.label)}
        <div class="group">
          <div class="heading" id="nav-group-{index}">{group.label}</div>
          <ul aria-labelledby="nav-group-{index}">
            {#each group.links as link (link.key)}
              {@const Icon = icons[link.key]}
              <li>
                <a
                  href={link.key === "myUsage" ? link.href : gateways.href(link.href)}
                  aria-current={section === link.key ? "page" : undefined}
                  title={collapsed ? link.label : undefined}
                >
                  <Icon size={16} />
                  <span class="label">{link.label}</span>
                </a>
              </li>
            {/each}
          </ul>
        </div>
      {/each}
    </nav>
    <div class="foot">
      <a class="row" href={DOCS_URL} target="_blank" rel="noopener noreferrer" title={collapsed ? "Documentation" : undefined}>
        <BookOpen size={16} />
        <span class="label docs">Documentation<ExternalLink size={12} class="ext" /></span>
      </a>
      <button
        type="button"
        class="row"
        aria-label="Switch to {switchTo} theme"
        title={collapsed ? `Switch to ${switchTo} theme` : undefined}
        onclick={() => theme.toggle()}
      >
        {#if mode === "dark"}<Sun size={16} />{:else}<Moon size={16} />{/if}
        <span class="label" aria-hidden="true">{mode === "dark" ? "Light theme" : "Dark theme"}</span>
      </button>
      <button
        type="button"
        class="row"
        aria-label={collapsed ? "Expand sidebar" : "Collapse sidebar"}
        aria-expanded={!collapsed}
        title={collapsed ? "Expand sidebar" : undefined}
        onclick={() => (collapsed = !collapsed)}
      >
        {#if collapsed}<PanelLeftOpen size={16} />{:else}<PanelLeftClose size={16} />{/if}
        <span class="label" aria-hidden="true">Collapse</span>
      </button>
    </div>
  </div>
</aside>

<style>
  .sider {
    flex: none;
    width: 240px;
    background: var(--surface-nav);
    border-right: 1px solid var(--line);
  }

  .sider.collapsed {
    width: 68px;
  }

  .inner {
    position: sticky;
    top: 56px;
    display: flex;
    flex-direction: column;
    height: calc(100vh - 56px);
    padding-top: 8px;
  }

  .gateway {
    display: flex;
    flex-direction: column;
    gap: 6px;
    margin: 0 8px 8px;
    padding: 0 4px 10px;
    border-bottom: 1px solid var(--line);
  }

  .gateway label {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    color: var(--muted);
    font-size: 12px;
    font-weight: 600;
  }

  .gateway select {
    width: 100%;
  }

  .collapsed .gateway {
    margin: 0 0 8px;
    padding: 0 8px 8px;
  }

  nav {
    flex: 1 1 auto;
    min-height: 0;
    overflow-x: hidden;
    overflow-y: auto;
  }

  ul {
    margin: 0;
    padding: 0;
    list-style: none;
  }

  .group + .group {
    margin-top: 12px;
  }

  .heading {
    padding: 4px 20px 2px;
    color: var(--muted);
    font-size: 12px;
    font-weight: 600;
    white-space: nowrap;
    user-select: none;
  }

  .collapsed .group + .group {
    margin-top: 6px;
  }

  .collapsed .group + .group::before {
    content: "";
    display: block;
    margin: 0 16px 6px;
    border-top: 1px solid var(--line);
  }

  nav a {
    display: flex;
    align-items: center;
    gap: 10px;
    height: 40px;
    margin: 2px 8px;
    padding: 0 12px;
    border-radius: var(--radius);
    color: var(--text);
    text-decoration: none;
    white-space: nowrap;
    user-select: none;
  }

  nav a[aria-current="page"] {
    background: var(--selected);
    color: var(--primary-text);
  }

  :global(:root[data-theme="dark"]) nav a[aria-current="page"] {
    color: var(--text);
  }

  .collapsed nav a {
    justify-content: center;
    padding: 0;
  }

  .collapsed .label,
  .collapsed .heading {
    position: absolute;
    width: 1px;
    height: 1px;
    margin: -1px;
    padding: 0;
    overflow: hidden;
    clip: rect(0, 0, 0, 0);
    white-space: nowrap;
  }

  .foot {
    margin-top: auto;
    padding: 8px;
    border-top: 1px solid var(--line);
  }

  .row {
    display: flex;
    align-items: center;
    gap: 10px;
    width: 100%;
    margin: 2px 0;
    padding: 8px 24px;
    border: 0;
    border-radius: var(--radius);
    background: transparent;
    color: var(--muted);
    font: inherit;
    text-align: left;
    text-decoration: none;
    white-space: nowrap;
    cursor: pointer;
  }

  .docs {
    display: inline-flex;
    align-items: center;
    gap: 5px;
  }

  .docs :global(.ext) {
    opacity: 0.7;
  }

  .collapsed .row {
    justify-content: center;
    padding: 8px;
  }

  .row:focus-visible,
  nav a:focus-visible {
    outline-offset: -2px;
  }

  @media (hover: hover) {
    nav a:hover {
      background: var(--hover);
      text-decoration: none;
    }

    nav a[aria-current="page"]:hover {
      background: var(--selected);
    }

    .row:hover {
      background: var(--line);
      color: var(--text);
      text-decoration: none;
    }
  }
</style>
