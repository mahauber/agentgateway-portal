<script lang="ts">
  let { name }: { name: string } = $props();
</script>

<h1>Admins only</h1>
<div class="card notice">
  <strong>You are signed in as {name}, but this portal is open to admins only.</strong>
  <span>It manages the virtual keys and cost data of the gateway. Ask an admin of the gateway if you need a key.</span>
</div>
