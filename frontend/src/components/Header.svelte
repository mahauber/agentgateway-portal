<script lang="ts">
  import Coins from "@lucide/svelte/icons/coins";
  import KeyRound from "@lucide/svelte/icons/key-round";
  import LogOut from "@lucide/svelte/icons/log-out";
  import ScrollText from "@lucide/svelte/icons/scroll-text";
  import UserRound from "@lucide/svelte/icons/user-round";
  import { PRODUCT } from "../lib/routes";
  import type { Me } from "../lib/types";

  let { me, section, title }: { me: Me | null; section: string; title: string } = $props();

  const links = [
    { key: "keys", label: "Keys", href: "/", icon: KeyRound },
    { key: "audit", label: "Audit log", href: "/audit", icon: ScrollText },
    { key: "costs", label: "Cost data", href: "/costs", icon: Coins },
  ];
</script>

<header>
  <a class="brand" href="/" aria-label={PRODUCT}>
    <svg viewBox="0 0 32 32" aria-hidden="true">
      <rect width="32" height="32" rx="7" class="logo" />
      <circle cx="12" cy="16" r="5" fill="none" stroke="#fff" stroke-width="2.6" />
      <path d="M17 16h9m-3 0v4m-3-4v3" stroke="#fff" stroke-width="2.6" stroke-linecap="round" />
    </svg>
    <span class="product">{PRODUCT}</span>
    <span class="section" aria-hidden="true">{title}</span>
  </a>
  {#if me?.admin}
    <nav aria-label="Main navigation">
      {#each links as link (link.key)}
        <a href={link.href} aria-current={section === link.key ? "page" : undefined}>
          <link.icon size={16} />{link.label}
        </a>
      {/each}
    </nav>
  {/if}
  {#if me}
    <span class="who"><UserRound size={14} />{me.name}<span class="role">{me.admin ? " · admin" : ""}</span></span>
    <form class="out" method="post" action="/auth/logout">
      <button type="submit" class="btn"><LogOut size={16} />Sign out</button>
    </form>
  {/if}
</header>

<style>
  header {
    position: sticky;
    top: 0;
    z-index: 2;
    display: grid;
    grid-template-columns: auto 1fr auto auto;
    grid-template-areas: "brand nav who out";
    align-items: center;
    gap: 8px 24px;
    min-height: 56px;
    padding: 0 16px;
    background: var(--surface-nav);
    border-bottom: 1px solid var(--line);
  }

  .brand {
    grid-area: brand;
    display: flex;
    align-items: center;
    gap: 10px;
    margin-left: -8px;
    padding: 4px 8px;
    border-radius: var(--radius);
    color: var(--text);
    font-weight: 700;
    font-size: 17px;
    text-decoration: none;
  }

  .brand svg {
    width: 26px;
    height: 26px;
    flex: none;
  }

  .logo {
    fill: var(--primary);
  }

  .section {
    display: none;
  }

  nav {
    grid-area: nav;
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 4px;
  }

  nav a {
    display: inline-flex;
    align-items: center;
    gap: 8px;
    padding: 8px 12px;
    border-radius: var(--radius);
    text-decoration: none;
    color: var(--text);
  }

  nav a[aria-current="page"] {
    font-weight: 600;
    color: var(--primary-text);
    background: var(--selected);
  }

  :global(:root[data-theme="dark"]) nav a[aria-current="page"] {
    color: var(--text);
  }

  @media (hover: hover) {
    .brand:hover {
      background: var(--line);
      text-decoration: none;
    }

    nav a:hover {
      text-decoration: none;
      background: var(--hover);
    }

    nav a[aria-current="page"]:hover {
      background: var(--selected);
    }
  }

  .who {
    grid-area: who;
    justify-self: end;
    display: inline-flex;
    align-items: center;
    gap: 6px;
    color: var(--muted);
    font-size: 13px;
  }

  .out {
    grid-area: out;
    margin: 0;
  }

  .out .btn {
    min-height: 32px;
    padding: 0 12px;
  }

  @media (max-width: 560px) {
    header {
      grid-template-columns: 1fr auto;
      grid-template-areas:
        "brand who"
        "nav out";
      padding: 8px 16px;
      gap: 4px 12px;
    }

    .brand {
      font-size: 16px;
    }

    .product,
    .role {
      display: none;
    }

    .section {
      display: inline;
    }

    nav a {
      padding: 11px 10px;
    }

    nav a :global(.lucide) {
      display: none;
    }

    .out .btn {
      min-height: 44px;
      font-size: 14px;
    }
  }
</style>
