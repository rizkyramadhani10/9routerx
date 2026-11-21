<!-- 9RouterX Custom Features Suite -->
<script lang="ts">
  import { onMount } from 'svelte'
  import Card from '../lib/ui/Card.svelte'
  import Button from '../lib/ui/Button.svelte'
  import Badge from '../lib/ui/Badge.svelte'
  import Input from '../lib/ui/Input.svelte'
  import { notifications } from '../lib/notifications'

  interface HarvesterStatus {
    running: boolean
    target: number
    loopMins: number
    lastRunAt: string
    status: string
    logs: string[]
  }

  interface CustomStatus {
    activeProxies: number
    totalProxies: number
    ocBridgeUrl: string
    harvester: HarvesterStatus
  }

  let status = $state<CustomStatus>({
    activeProxies: 0,
    totalProxies: 0,
    ocBridgeUrl: 'http://100.94.152.29:20129',
    harvester: {
      running: false,
      target: 5,
      loopMins: 0,
      lastRunAt: '',
      status: 'Idle',
      logs: [],
    },
  })

  let loading = $state(true)
  let harvestTarget = $state(5)
  let harvestLoop = $state(0)
  let harvesting = $state(false)
  let pruning = $state(false)

  let pingingBridge = $state(false)
  let bridgeStatus = $state<{ online?: boolean; latency?: number; status?: number; error?: string } | null>(null)

  let pollInterval: any = null

  async function fetchStatus() {
    try {
      const res = await fetch('/api/custom-features/status')
      if (res.ok) {
        const data = await res.json()
        status = data
        harvesting = data.harvester?.running || false
      }
    } catch (e) {
      // Ignore transient fetch errors
    } finally {
      loading = false
    }
  }

  async function startHarvest() {
    harvesting = true
    try {
      const res = await fetch('/api/custom-features/harvest', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          action: 'start',
          target: Number(harvestTarget) || 5,
          loop: Number(harvestLoop) || 0,
        }),
      })
      const data = await res.json()
      if (res.ok) {
        notifications.success(data.message || 'Harvester started!')
        fetchStatus()
      } else {
        notifications.error(data.error || 'Failed to start harvester')
      }
    } catch (e: any) {
      notifications.error(e.message || 'Network error')
    }
  }

  async function stopHarvest() {
    try {
      const res = await fetch('/api/custom-features/harvest', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ action: 'stop' }),
      })
      if (res.ok) {
        notifications.info('Harvester stopping...')
        harvesting = false
        fetchStatus()
      }
    } catch (e: any) {
      notifications.error(e.message)
    }
  }

  async function runPrune() {
    pruning = true
    try {
      const res = await fetch('/api/custom-features/prune', { method: 'POST' })
      if (res.ok) {
        notifications.success('Pruning cycle started! Checking existing proxies in parallel...')
        fetchStatus()
      }
    } catch (e: any) {
      notifications.error(e.message)
    } finally {
      pruning = false
    }
  }

  async function pingOpenCodeBridge() {
    pingingBridge = true
    try {
      const res = await fetch('/api/custom-features/opencode-ping')
      if (res.ok) {
        const data = await res.json()
        bridgeStatus = data
        if (data.online) {
          notifications.success(`Bridge online! (${data.latency}ms)`)
        } else {
          notifications.warning(`Bridge unreachable: ${data.error || 'Timeout'}`)
        }
      }
    } catch (e: any) {
      notifications.error(e.message)
    } finally {
      pingingBridge = false
    }
  }

  onMount(() => {
    fetchStatus()
    pollInterval = setInterval(fetchStatus, 3000)
    return () => {
      if (pollInterval) clearInterval(pollInterval)
    }
  })
</script>

<div class="space-y-6">
  <!-- Header Banner -->
  <div class="flex flex-col gap-2 md:flex-row md:items-center md:justify-between">
    <div>
      <div class="flex items-center gap-2">
        <h1 class="text-2xl font-bold tracking-tight">Custom Features Suite</h1>
        <Badge variant="outline" class="border-primary/40 text-primary text-xs">Ported from XRouter</Badge>
      </div>
      <p class="text-sm text-text-muted mt-1">
        Dedicated automation suite for High-Speed Auto Proxy Harvesting and Remote OpenCode Daemon bridging.
      </p>
    </div>
    <div class="flex items-center gap-2">
      <Button variant="outline" size="sm" onclick={fetchStatus} disabled={loading}>
        <span class="material-symbols-outlined text-sm {loading ? 'animate-spin' : ''}">refresh</span>
        Refresh
      </Button>
    </div>
  </div>

  <!-- KPI Overview Cards -->
  <div class="grid grid-cols-1 gap-4 sm:grid-cols-3">
    <Card class="p-4">
      <div class="text-xs font-medium text-text-muted">Active Live Proxies</div>
      <div class="mt-2 flex items-baseline gap-2">
        <span class="text-2xl font-bold text-emerald-400">{status.activeProxies}</span>
        <span class="text-xs text-text-muted">/ {status.totalProxies} total</span>
      </div>
      <div class="mt-2 text-xs text-text-muted flex items-center gap-1">
        <span class="inline-block w-2 h-2 rounded-full {status.activeProxies > 0 ? 'bg-emerald-500' : 'bg-amber-500'}"></span>
        {status.activeProxies > 0 ? 'Pool healthy' : 'Pool needs harvest'}
      </div>
    </Card>

    <Card class="p-4">
      <div class="text-xs font-medium text-text-muted">Harvester Worker (Turbo)</div>
      <div class="mt-2 flex items-baseline gap-2">
        <span class="text-lg font-bold {status.harvester?.running ? 'text-amber-400' : 'text-text-muted'}">
          {status.harvester?.running ? 'Active (Scanning)' : 'Idle'}
        </span>
      </div>
      <div class="mt-2 text-xs text-text-muted truncate">
        {status.harvester?.status || 'Ready'}
      </div>
    </Card>

    <Card class="p-4">
      <div class="text-xs font-medium text-text-muted">OpenCode VPS Bridge</div>
      <div class="mt-2 flex items-baseline gap-2">
        {#if bridgeStatus?.online}
          <span class="text-lg font-bold text-emerald-400">Online ({bridgeStatus.latency}ms)</span>
        {:else if bridgeStatus && !bridgeStatus.online}
          <span class="text-lg font-bold text-rose-400">Unreachable</span>
        {:else}
          <span class="text-lg font-bold text-text-muted">Not Tested</span>
        {/if}
      </div>
      <div class="mt-2 text-xs text-text-muted truncate font-mono">
        {status.ocBridgeUrl}
      </div>
    </Card>
  </div>

  <!-- Feature 1: Auto Proxy Harvester -->
  <Card class="p-5">
    <div class="flex flex-col gap-4 lg:flex-row lg:items-start lg:justify-between">
      <div class="space-y-1">
        <div class="flex items-center gap-2">
          <span class="material-symbols-outlined text-primary">travel_explore</span>
          <h2 class="text-base font-semibold">Turbo Auto Proxy Harvester</h2>
          <Badge variant="outline" class="text-xs text-emerald-400 border-emerald-500/30">Turbo 120-Worker</Badge>
        </div>
        <p class="text-xs text-text-muted max-w-2xl">
          Prioritizes real-time live API feeds, runs 120-worker sub-second TCP handshakes (&lt;350ms) to drop dead sockets instantly, verifies HTTP tunnels through Cloudflare CDN trace, and injects verified live proxies directly into 9RouterX Proxy Pools.
        </p>
      </div>

      <div class="flex flex-wrap items-center gap-2">
        {#if harvesting}
          <Button variant="danger" size="sm" onclick={stopHarvest}>
            <span class="material-symbols-outlined text-sm">stop</span>
            Stop Harvester
          </Button>
        {:else}
          <Button variant="primary" size="sm" onclick={startHarvest} disabled={harvesting}>
            <span class="material-symbols-outlined text-sm">rocket_launch</span>
            Start Harvesting
          </Button>
        {/if}

        <Button variant="outline" size="sm" onclick={runPrune} disabled={pruning || harvesting}>
          <span class="material-symbols-outlined text-sm">cleaning_services</span>
          Prune Dead
        </Button>

        <a href="/dashboard/proxy-pools" class="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium rounded-md border border-[var(--app-border)] hover:bg-[var(--app-card-hover)] transition-colors">
          <span class="material-symbols-outlined text-sm">hub</span>
          View Proxy Pools
        </a>
      </div>
    </div>

    <!-- Controls Row -->
    <div class="mt-4 grid grid-cols-1 sm:grid-cols-3 gap-3 border-t border-[var(--app-border)] pt-4">
      <div>
        <label for="harvest-target" class="block text-xs font-medium text-text-muted mb-1">Target Live Proxies to Find</label>
        <input
          id="harvest-target"
          type="number"
          min="1"
          max="50"
          bind:value={harvestTarget}
          disabled={harvesting}
          class="w-full px-3 py-1.5 text-xs rounded-md border border-[var(--app-border)] bg-[var(--app-input-bg)] text-text-primary"
        />
      </div>

      <div>
        <label for="harvest-loop" class="block text-xs font-medium text-text-muted mb-1">Auto-Loop Interval (Minutes, 0 = once)</label>
        <input
          id="harvest-loop"
          type="number"
          min="0"
          max="360"
          bind:value={harvestLoop}
          disabled={harvesting}
          class="w-full px-3 py-1.5 text-xs rounded-md border border-[var(--app-border)] bg-[var(--app-input-bg)] text-text-primary"
        />
      </div>

      <div class="flex flex-col justify-end">
        <span class="text-xs text-text-muted">
          Last cycle: <span class="text-text-primary font-mono">{status.harvester?.lastRunAt || 'Never'}</span>
        </span>
      </div>
    </div>

    <!-- Live Console Log View -->
    <div class="mt-4 space-y-1.5">
      <div class="flex items-center justify-between text-xs text-text-muted">
        <span>Live Harvester Logs</span>
        {#if harvesting}
          <span class="flex items-center gap-1 text-amber-400">
            <span class="inline-block w-2 h-2 rounded-full bg-amber-400 animate-ping"></span>
            Running...
          </span>
        {/if}
      </div>
      <div class="h-44 w-full overflow-y-auto rounded-lg border border-[var(--app-border)] bg-black/60 p-3 font-mono text-xs text-emerald-400/90 leading-relaxed space-y-1">
        {#if status.harvester?.logs && status.harvester.logs.length > 0}
          {#each status.harvester.logs as log}
            <div class="break-all">{log}</div>
          {/each}
        {:else}
          <div class="text-text-muted">No logs recorded yet. Click "Start Harvesting" to begin.</div>
        {/if}
      </div>
    </div>
  </Card>

  <!-- Feature 2: OpenCode VPS Remote Bridge -->
  <Card class="p-5">
    <div class="flex flex-col gap-4 lg:flex-row lg:items-start lg:justify-between">
      <div class="space-y-1">
        <div class="flex items-center gap-2">
          <span class="material-symbols-outlined text-emerald-400">settings_ethernet</span>
          <h2 class="text-base font-semibold">OpenCode VPS Remote Bridge</h2>
          <Badge variant="outline" class="text-xs">Tailscale / WireGuard / Botkeep</Badge>
        </div>
        <p class="text-xs text-text-muted max-w-2xl">
          Routes heavy OpenCode daemon traffic (<code class="font-mono text-primary">oc/*</code> models like <code class="font-mono text-primary">oc/big-pickle</code>) directly to your remote VPS singleton daemon bridge without burning local CPU or memory.
        </p>
      </div>

      <div class="flex items-center gap-2">
        <Button variant="outline" size="sm" onclick={pingOpenCodeBridge} disabled={pingingBridge}>
          <span class="material-symbols-outlined text-sm {pingingBridge ? 'animate-spin' : ''}">speed</span>
          {pingingBridge ? 'Testing...' : 'Test Bridge Connection'}
        </Button>
      </div>
    </div>

    <div class="mt-4 grid grid-cols-1 md:grid-cols-2 gap-4 border-t border-[var(--app-border)] pt-4">
      <div class="rounded-md border border-[var(--app-border)] bg-[var(--app-card-bg)] p-3 space-y-2">
        <div class="flex justify-between text-xs">
          <span class="text-text-muted">Bridge Target URL:</span>
          <span class="font-mono text-emerald-400">{status.ocBridgeUrl}</span>
        </div>
        <div class="flex justify-between text-xs items-center">
          <span class="text-text-muted">Connection Status:</span>
          {#if bridgeStatus?.online}
            <span class="text-emerald-400 font-bold flex items-center gap-1">
              <span class="inline-block w-2 h-2 rounded-full bg-emerald-400"></span>
              Connected ({bridgeStatus.latency}ms)
            </span>
          {:else if bridgeStatus && !bridgeStatus.online}
            <span class="text-rose-400 font-bold flex items-center gap-1">
              <span class="inline-block w-2 h-2 rounded-full bg-rose-400"></span>
              Unreachable
            </span>
          {:else}
            <span class="text-text-muted">Not Tested</span>
          {/if}
        </div>
      </div>

      <div class="rounded-md border border-[var(--app-border)] bg-[var(--app-card-bg)] p-3 space-y-1 text-xs text-text-muted">
        <div class="font-semibold text-text-primary">Plug &amp; Play Botkeep Bridge</div>
        <p>
          Deploy the standalone zip package (<code class="font-mono text-primary">botkeep-opencode-bridge.zip</code>) to botkeep.cloud or any Linux container with zero configuration.
        </p>
      </div>
    </div>
  </Card>
</div>
