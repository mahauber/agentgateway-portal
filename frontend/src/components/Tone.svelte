<script lang="ts">
  import type { Tone } from "../lib/keys";

  let { tone, label }: { tone: Tone; label: string } = $props();
</script>

<span class="status tone-{tone}">{label}</span>
