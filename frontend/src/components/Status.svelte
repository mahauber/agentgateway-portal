<script lang="ts">
  let {
    loading,
    error,
    hasData,
    what = "The data",
  }: { loading: boolean; error: string; hasData: boolean; what?: string } = $props();
</script>

{#if error}
  <div class="card alert" role="alert">
    <strong>{what} could not be loaded.</strong>
    <span>{error}</span>
  </div>
{:else if loading && !hasData}
  <p class="muted loading" role="status">Loading…</p>
{/if}
