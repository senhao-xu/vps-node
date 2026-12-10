<script setup lang="ts">
import { onUnmounted, ref } from 'vue'
import { RefreshCw } from 'lucide-vue-next'
import { ApiError, errorMessage } from '@/api/http'
import { getServer, refreshServerPublicIp } from '@/api/servers'
import type { ServerDetail } from '@/api/types'
import { useToastStore } from '@/stores/toast'

const props = defineProps<{
  serverId: number
  syncedAt: string | null
}>()

const emit = defineEmits<{
  (e: 'updated', server: ServerDetail): void
}>()

const toast = useToastStore()

// The wait covers the default 30s heartbeat period plus one probe per
// address family (5s timeout each), with room to spare.
const POLL_INTERVAL_MS = 2500
const WAIT_TIMEOUT_MS = 60000
const REFRESH_HINT = '让 Agent 重新探测公网 IPv4 / IPv6'
const SYNCED_MESSAGE = '公网 IPv4 / IPv6 已同步'
const NO_RESPONSE_MESSAGE = 'Agent 未响应公网 IP 同步，请确认 Agent 在线且为最新版本'

const refreshing = ref(false)
const pollTimer = ref<ReturnType<typeof setTimeout> | null>(null)

/**
 * Staleness guard: every click and the unmount bump `generation`, and a
 * result of an older generation is dropped — no emit, no toast, no
 * rescheduling. The public IP rarely changes, so completion cannot be read
 * off the addresses; it is the change of `public_ip_refreshed_at` instead.
 */
let generation = 0
let unmounted = false

function isStale(seq: number): boolean {
  return seq !== generation || unmounted
}

function clearPollTimer(): void {
  if (pollTimer.value !== null) {
    clearTimeout(pollTimer.value)
    pollTimer.value = null
  }
}

function stopWaiting(): void {
  clearPollTimer()
  refreshing.value = false
}

function schedulePoll(seq: number, serverId: number, before: string | null, deadline: number): void {
  pollTimer.value = setTimeout(() => {
    pollTimer.value = null
    void pollOnce(seq, serverId, before, deadline)
  }, POLL_INTERVAL_MS)
}

async function pollOnce(seq: number, serverId: number, before: string | null, deadline: number): Promise<void> {
  if (isStale(seq)) return
  try {
    const detail = await getServer(serverId)
    if (isStale(seq)) return
    emit('updated', detail)
    if (detail.public_ip_refreshed_at !== null && detail.public_ip_refreshed_at !== before) {
      stopWaiting()
      toast.show(SYNCED_MESSAGE, 'success')
      return
    }
  } catch {
    if (isStale(seq)) return
  }
  if (Date.now() >= deadline) {
    stopWaiting()
    toast.show(NO_RESPONSE_MESSAGE)
    return
  }
  schedulePoll(seq, serverId, before, deadline)
}

async function refresh(): Promise<void> {
  if (refreshing.value) return
  const seq = ++generation
  const serverId = props.serverId
  // Captured at click time: the page replaces its server on every poll, so
  // the prop keeps moving while the wait is running.
  const before = props.syncedAt
  refreshing.value = true
  try {
    await refreshServerPublicIp(serverId)
  } catch (err) {
    if (isStale(seq)) return
    // 409: a refresh is already waiting for this agent — join that wait.
    if (!(err instanceof ApiError && err.status === 409)) {
      refreshing.value = false
      toast.show(errorMessage(err), 'danger')
      return
    }
  }
  if (isStale(seq)) return
  schedulePoll(seq, serverId, before, Date.now() + WAIT_TIMEOUT_MS)
}

onUnmounted(() => {
  unmounted = true
  generation += 1
  clearPollTimer()
  refreshing.value = false
})
</script>

<template>
  <button
    type="button"
    class="btn ghost small"
    :disabled="refreshing"
    :title="REFRESH_HINT"
    :aria-label="REFRESH_HINT"
    :aria-busy="refreshing"
    @click="refresh"
  >
    <RefreshCw
      :size="13"
      :class="{ spin: refreshing }"
      aria-hidden="true"
    />
    {{ refreshing ? '同步中…' : '刷新' }}
  </button>
</template>

<style scoped>
.spin {
  animation: spin 0.9s linear infinite;
}

@keyframes spin {
  to {
    transform: rotate(360deg);
  }
}
</style>
