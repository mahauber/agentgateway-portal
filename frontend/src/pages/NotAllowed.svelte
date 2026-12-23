<script lang="ts">
  let { name }: { name: string } = $props();
</script>

<h1>No access</h1>
<div class="card notice">
  <strong>You are signed in as {name}, but this page is not open to you.</strong>
  <span>Your own usage and the keys you own are on <a href="/my-usage">My usage</a>. Ask an admin of the gateway if you need a key or this page.</span>
</div>
