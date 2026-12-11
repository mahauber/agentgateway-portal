<script lang="ts">
  let { path }: { path: string } = $props();

  const links = [
    { label: "Keys", href: "/" },
    { label: "Audit log", href: "/audit" },
    { label: "Cost data", href: "/costs" },
  ];
</script>

<header>
  <div class="brand">
    <svg viewBox="0 0 32 32" aria-hidden="true">
      <rect width="32" height="32" rx="7" fill="var(--blue)" />
      <circle cx="12" cy="16" r="5" fill="none" stroke="#fff" stroke-width="2.6" />
      <path d="M17 16h9m-3 0v4m-3-4v3" stroke="#fff" stroke-width="2.6" stroke-linecap="round" />
    </svg>
    agentgateway portal
  </div>
  <nav aria-label="Main navigation">
    {#each links as link (link.href)}
      <a href={link.href} aria-current={path === link.href ? "page" : undefined}>{link.label}</a>
    {/each}
  </nav>
</header>

<style>
  header {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 8px 24px;
    padding: 10px 24px;
    background: var(--surface);
    border-bottom: 1px solid var(--line);
  }

  .brand {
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
  }

  nav {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 4px;
    flex: 1 1 auto;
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

  @media (max-width: 560px) {
    header {
      padding: 10px 16px;
    }

    nav a {
      padding: 11px 10px;
    }
  }
</style>
