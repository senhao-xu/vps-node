<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Radar, RefreshCw, Server as ServerIcon } from 'lucide-vue-next'
import { getServer } from '@/api/servers'
import { errorMessage } from '@/api/http'
import type { DetectionsOverview, ServerDetail } from '@/api/types'
import ErrorBanner from '@/components/ErrorBanner.vue'
import ServerDetectionsPanel from '@/components/ServerDetectionsPanel.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import ResourceHeader from '@/components/ui/ResourceHeader.vue'
import { regionCode } from '@/utils/avatar'
import { serverStatusInfo } from '@/utils/labels'

const route = useRoute()
const router = useRouter()

const serverId = computed(() => {
  const raw = route.params.id
  const id = typeof raw === 'string' ? Number(raw) : NaN
  return Number.isInteger(id) && id > 0 ? id : null
})

const server = ref<ServerDetail | null>(null)
const epoch = ref<number | null>(null)
const error = ref('')

const backPath = computed(() => (serverId.value !== null ? `/servers/${serverId.value}` : '/servers'))

let loadSeq = 0

async function loadServer() {
  const id = serverId.value
  if (id === null) {
    loadSeq += 1
    error.value = '无效的服务器 ID'
    return
  }
  const seq = ++loadSeq
  error.value = ''
  try {
    const detail = await getServer(id)
    if (seq !== loadSeq || id !== serverId.value) return
    server.value = detail
  } catch (err) {
    if (seq !== loadSeq || id !== serverId.value) return
    error.value = errorMessage(err)
    if ((err as { status?: number }).status === 404) {
      void router.replace('/servers')
    }
  }
}

function onLoaded(overview: DetectionsOverview) {
  epoch.value = overview.epoch
}

watch(serverId, () => {
  void loadServer()
})

onMounted(() => {
  void loadServer()
})

onUnmounted(() => {
  loadSeq += 1
})
</script>

<template>
  <section class="page">
    <ResourceHeader
      :title="server ? `${server.name} · 线路检测` : '线路检测'"
      :back-to="backPath"
      back-label="返回服务器详情"
      :monogram="server ? regionCode(server.region, server.name) : undefined"
      :icon="Radar"
    >
      <template #status>
        <StatusBadge
          v-if="server"
          v-bind="serverStatusInfo(server.status)"
        />
      </template>
      <template #meta>
        <span class="resource-meta-item">
          <ServerIcon :size="14" />
          ID <strong class="mono">#{{ serverId ?? '—' }}</strong>
        </span>
        <span class="resource-meta-item">
          <RefreshCw :size="14" />
          检测代次 <strong class="mono">#{{ epoch ?? '—' }}</strong>
        </span>
      </template>
    </ResourceHeader>

    <ErrorBanner
      :message="error"
      @dismiss="error = ''"
    />

    <ServerDetectionsPanel
      v-if="serverId !== null"
      :server-id="serverId"
      @loaded="onLoaded"
    />
  </section>
</template>
