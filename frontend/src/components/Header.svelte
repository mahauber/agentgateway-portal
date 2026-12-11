<script lang="ts">
  import type { Me } from "../lib/types";

  let { me, section, title }: { me: Me | null; section: string; title: string } = $props();

  const links = [
    { key: "keys", label: "Keys", href: "/" },
    { key: "audit", label: "Audit log", href: "/audit" },
    { key: "costs", label: "Cost data", href: "/costs" },
  ];
</script>

<header>
  <div class="brand">
    <svg viewBox="0 0 32 32" aria-hidden="true">
      <rect width="32" height="32" rx="7" class="logo" />
      <circle cx="12" cy="16" r="5" fill="none" stroke="#fff" stroke-width="2.6" />
      <path d="M17 16h9m-3 0v4m-3-4v3" stroke="#fff" stroke-width="2.6" stroke-linecap="round" />
    </svg>
    <span class="product">agentgateway portal</span>
    <span class="section" aria-hidden="true">{title}</span>
  </div>
  {#if me?.admin}
    <nav aria-label="Main navigation">
      {#each links as link (link.key)}
        <a href={link.href} aria-current={section === link.key ? "page" : undefined}>{link.label}</a>
      {/each}
    </nav>
  {/if}
  {#if me}
    <span class="who">{me.name}<span class="role">{me.admin ? " · admin" : ""}</span></span>
    <form class="out" method="post" action="/auth/logout">
      <button type="submit" class="btn">Sign out</button>
    </form>
  {/if}
</header>

<style>
  header {
    display: grid;
    grid-template-columns: auto 1fr auto auto;
    grid-template-areas: "brand nav who out";
    align-items: center;
    gap: 8px 24px;
    padding: 10px 24px;
    background: var(--surface);
    border-bottom: 1px solid var(--line);
  }

  .brand {
    grid-area: brand;
    display: flex;
    align-items: center;
    gap: 10px;
    font-family: var(--display);
    font-weight: 600;
    font-size: 18px;
  }

  .brand svg {
    width: 26px;
    height: 26px;
    flex: none;
  }

  .logo {
    fill: var(--blue);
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
    padding: 11px 14px;
    border-radius: 6px;
    text-decoration: none;
    color: var(--text);
  }

  nav a[aria-current="page"] {
    font-weight: 600;
    background: var(--selected);
  }

  @media (hover: hover) {
    nav a:hover {
      color: var(--text);
      background: var(--bg);
    }

    nav a[aria-current="page"]:hover {
      background: var(--selected);
    }
  }

  .who {
    grid-area: who;
    justify-self: end;
    color: var(--muted);
    font-size: 14px;
  }

  .out {
    grid-area: out;
    margin: 0;
  }

  .out .btn {
    padding: 0 16px;
  }

  @media (max-width: 560px) {
    header {
      grid-template-columns: 1fr auto;
      grid-template-areas:
        "brand who"
        "nav out";
      padding: 12px 16px 8px;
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

    .out .btn {
      padding: 0 12px;
      font-size: 14px;
    }
  }
</style>
