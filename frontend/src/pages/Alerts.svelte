<script lang="ts">
  import Send from "@lucide/svelte/icons/send";
  import Status from "../components/Status.svelte";
  import Tone from "../components/Tone.svelte";
  import type { Access } from "../lib/access";
  import { channelTypeLabel, ruleLabel, subjectHref, subjectOf, thresholdOf } from "../lib/alerts";
  import { api, errorMessage } from "../lib/api";
  import { formatRecent } from "../lib/format";
  import { Resource } from "../lib/resource.svelte";
  import type { AlertEntry, AlertList } from "../lib/types";

  let { access }: { access: Access } = $props();

  const now = new Date();
  const list = new Resource<AlertList>();
  let testing = $state("");
  let results: Record<string, { tone: "ok" | "bad"; text: string }> = $state({});

  list.load(() => api.alerts());

  async function test(name: string) {
    testing = name;
    try {
      const { alert } = await api.testChannel(name);
      results[name] =
        alert.status === "sent"
          ? { tone: "ok", text: "Test message sent." }
          : { tone: "bad", text: `Not sent: ${alert.error ?? "the channel refused it"}` };
      list.load(() => api.alerts());
    } catch (error) {
      results[name] = { tone: "bad", text: errorMessage(error) };
    } finally {
      testing = "";
    }
  }

  function attempts(a: AlertEntry): string {
    return a.attempts > 1 ? `${a.attempts} tries, last ${formatRecent(a.last_at, now)}` : "";
  }
</script>

<div class="titlerow">
  <div>
    <h1>Alerts</h1>
    <div class="sub">
      Messages about keys to the channel each key names, about budgets to the channel each budget names or the admin
      channel, and about lost prices to the admin channel · each at most once per month
    </div>
  </div>
</div>

<Status loading={list.loading} error={list.error} hasData={list.data !== null} what="The alerts" />

{#if list.data}
  <section class="card titled" aria-labelledby="channels">
    <h2 id="channels" class="card-head">Channels</h2>
    <div class="card-body">
      {#if list.data.channels.length === 0}
        <p class="muted none">
          No channels are defined. Name them in the chart values under <code>alerts.channels</code>, with their URLs in
          Secrets.
        </p>
      {:else}
        <div class="scroll">
          <table>
            <thead>
              <tr>
                <th>Channel</th>
                <th>Type</th>
                <th>Receives</th>
                {#if access.write}<th><span class="sr-only">Test</span></th>{/if}
              </tr>
            </thead>
            <tbody>
              {#each list.data.channels as c (c.name)}
                <tr>
                  <td class="mono">{c.name}</td>
                  <td>{channelTypeLabel(c.type)}</td>
                  <td>
                    {c.admin
                      ? "Lost prices of models and budgets without a channel (admin channel)"
                      : "Alerts of the keys that choose it and of the budgets that name it"}
                  </td>
                  {#if access.write}
                    <td class="test">
                      <button
                        type="button"
                        class="btn"
                        disabled={testing !== ""}
                        aria-label="Send a test message to {c.name}"
                        onclick={() => test(c.name)}><Send size={14} />Send test</button
                      >
                      {#if results[c.name]}
                        <span class="small result" role="status"
                          ><Tone tone={results[c.name].tone} label={results[c.name].tone === "ok" ? "Sent" : "Failed"} />
                          {results[c.name].text}</span
                        >
                      {/if}
                    </td>
                  {/if}
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    </div>
  </section>

  <section class="card list" aria-label="Sent alerts">
    <div class="scroll">
      <table>
        <thead>
          <tr>
            <th>Time</th>
            <th>Alert</th>
            <th>About</th>
            <th>Channel</th>
            <th>Message</th>
            <th>Result</th>
          </tr>
        </thead>
        <tbody>
          {#each list.data.alerts as a (a.id)}
            {@const href = subjectHref(a)}
            {@const threshold = thresholdOf(a)}
            <tr>
              <td class="nowrap">{formatRecent(a.first_at, now)}</td>
              <td>{ruleLabel(a.rule)}{#if threshold}&nbsp;{threshold} %{/if}</td>
              <td>
                {#if href}<a {href}>{subjectOf(a)}</a>{:else}{subjectOf(a)}{/if}
                {#if a.gateway && a.gateway !== "default"}<span class="small">{a.gateway}</span>{/if}
              </td>
              <td class="mono">{a.channel}</td>
              <td class="message">{a.message}</td>
              <td>
                <Tone tone={a.status === "sent" ? "ok" : "bad"} label={a.status === "sent" ? "Sent" : "Failed"} />
                {#if a.error}<span class="small">{a.error}</span>{/if}
                {#if attempts(a)}<span class="small">· {attempts(a)}</span>{/if}
              </td>
            </tr>
          {:else}
            <tr><td colspan="6" class="empty-cell">No alerts sent yet.</td></tr>
          {/each}
        </tbody>
      </table>
    </div>
  </section>
{/if}

<style>
  .titled {
    margin-bottom: 16px;
  }

  .test {
    white-space: nowrap;
  }

  .result {
    margin-left: 8px;
  }

  .message {
    min-width: 280px;
  }

  .none {
    margin: 0;
  }
</style>
