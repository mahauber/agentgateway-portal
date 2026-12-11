<script lang="ts">
  import Header from "./components/Header.svelte";
</script>

<a class="skip" href="#main">Skip to content</a>
<Header path={window.location.pathname} />
<main id="main" class="main" tabindex="-1"></main>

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
