<script lang="ts">
  import LogOut from "@lucide/svelte/icons/log-out";
  import UserRound from "@lucide/svelte/icons/user-round";
  import { gateways } from "../lib/gateways.svelte";
  import { PRODUCT } from "../lib/routes";
  import type { Me } from "../lib/types";

  let { me, roles, title }: { me: Me | null; roles: string; title: string } = $props();
</script>

<header>
  <a class="brand" href={gateways.href("/")} aria-label={PRODUCT}>
    <svg viewBox="0 0 32 32" aria-hidden="true">
      <rect width="32" height="32" rx="7" class="logo" />
      <path d="M11 26.5V13a5.5 5.5 0 0 1 11 0v.5a5.5 5.5 0 0 1-5.5 5.5H11" fill="none" stroke="#fff" stroke-width="3.2" stroke-linecap="round" stroke-linejoin="round" />
      <circle cx="16.5" cy="13.4" r="2" fill="#ddd6fe" />
    </svg>
    <span class="product">{PRODUCT}</span>
    <span class="section" aria-hidden="true">{title}</span>
  </a>
  {#if me}
    <div class="end">
      <span class="who"><UserRound size={14} />{me.name}<span class="role">{roles ? ` · ${roles}` : ""}</span></span>
      <form method="post" action="/auth/logout">
        <button type="submit" class="btn"><LogOut size={16} />Sign out</button>
      </form>
    </div>
  {/if}
</header>

<style>
  header {
    position: sticky;
    top: 0;
    z-index: 2;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 16px;
    height: 56px;
    padding: 0 16px;
    background: var(--surface-nav);
    border-bottom: 1px solid var(--line);
  }

  .brand {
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
    white-space: nowrap;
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

  .end {
    display: flex;
    align-items: center;
    gap: 16px;
  }

  .who {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    color: var(--muted);
    font-size: 13px;
    white-space: nowrap;
  }

  form {
    margin: 0;
  }

  form .btn {
    min-height: 32px;
    padding: 0 12px;
  }

  @media (hover: hover) {
    .brand:hover {
      background: var(--line);
      text-decoration: none;
    }
  }

  @media (max-width: 560px) {
    header {
      padding: 0 12px 0 16px;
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

    .end {
      gap: 10px;
    }

    form .btn {
      min-height: 40px;
    }
  }
</style>
