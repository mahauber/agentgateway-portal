<script lang="ts">
  import Coins from "@lucide/svelte/icons/coins";
  import KeyRound from "@lucide/svelte/icons/key-round";
  import PanelLeftClose from "@lucide/svelte/icons/panel-left-close";
  import PanelLeftOpen from "@lucide/svelte/icons/panel-left-open";
  import ScrollText from "@lucide/svelte/icons/scroll-text";

  let { section }: { section: string } = $props();

  const links = [
    { key: "keys", label: "Keys", href: "/", icon: KeyRound },
    { key: "audit", label: "Audit log", href: "/audit", icon: ScrollText },
    { key: "costs", label: "Cost data", href: "/costs", icon: Coins },
  ];

  const narrow = matchMedia("(max-width: 991.98px)");
  let collapsed = $state(narrow.matches);

  $effect(() => {
    const follow = () => (collapsed = narrow.matches);
    narrow.addEventListener("change", follow);
    return () => narrow.removeEventListener("change", follow);
  });
</script>

<aside class="sider" class:collapsed>
  <nav aria-label="Main navigation">
    <ul>
      {#each links as link (link.key)}
        <li>
          <a
            href={link.href}
            aria-current={section === link.key ? "page" : undefined}
            title={collapsed ? link.label : undefined}
          >
            <link.icon size={16} />
            <span class="label">{link.label}</span>
          </a>
        </li>
      {/each}
    </ul>
  </nav>
  <div class="foot">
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
</aside>

<style>
  .sider {
    position: sticky;
    top: 56px;
    flex: none;
    align-self: flex-start;
    display: flex;
    flex-direction: column;
    width: 240px;
    height: calc(100vh - 56px);
    padding-top: 8px;
    background: var(--surface-nav);
    border-right: 1px solid var(--line);
  }

  .sider.collapsed {
    width: 68px;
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

  .collapsed .label {
    position: absolute;
    width: 1px;
    height: 1px;
    margin: -1px;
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
    cursor: pointer;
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
    }
  }
</style>
