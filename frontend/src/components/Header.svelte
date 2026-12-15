<script lang="ts">
  import LogOut from "@lucide/svelte/icons/log-out";
  import UserRound from "@lucide/svelte/icons/user-round";
  import { gateways } from "../lib/gateways.svelte";
  import { PRODUCT } from "../lib/routes";
  import type { Me } from "../lib/types";

  let { me, title }: { me: Me | null; title: string } = $props();
</script>

<header>
  <a class="brand" href={gateways.href("/")} aria-label={PRODUCT}>
    <svg viewBox="0 0 32 32" aria-hidden="true">
      <rect width="32" height="32" rx="7" class="logo" />
      <circle cx="12" cy="16" r="5" fill="none" stroke="#fff" stroke-width="2.6" />
      <path d="M17 16h9m-3 0v4m-3-4v3" stroke="#fff" stroke-width="2.6" stroke-linecap="round" />
    </svg>
    <span class="product">{PRODUCT}</span>
    <span class="section" aria-hidden="true">{title}</span>
  </a>
  {#if me}
    <div class="end">
      <span class="who"><UserRound size={14} />{me.name}<span class="role">{me.admin ? " · admin" : ""}</span></span>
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
