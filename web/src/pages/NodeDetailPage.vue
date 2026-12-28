<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { Pencil, QrCode, RefreshCw, Users, Waypoints } from 'lucide-vue-next'
import { getNode, getNodeUsers } from '@/api/nodes'
import { request } from '@/api/http'
import type { TrafficQueryParams, TrafficSeries } from '@/api/types'
import { usePolling } from '@/composables/usePolling'
import { useSnapshot } from '@/composables/useSnapshot'
import { protocolShortLabel } from '@/utils/avatar'
import { displayUserStatus } from '@/utils/labels'
import { formatBytes } from '@/utils/format'
import ResourceHeader from '@/components/ui/ResourceHeader.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import SearchInput from '@/components/ui/SearchInput.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import NodeFormDialog from '@/components/NodeFormDialog.vue'
import NodeShareDialog from '@/components/NodeShareDialog.vue'
import NodeUserAuthDialog from '@/components/NodeUserAuthDialog.vue'
import NodeHealthPanel from '@/components/NodeHealthPanel.vue'
import NodeSpeed from '@/components/NodeSpeed.vue'
import LiveConnections from '@/components/LiveConnections.vue'
import TrafficTrendCard from '@/components/TrafficTrendCard.vue'
import DataTable, { type Column } from '@/components/DataTable.vue'

const route = useRoute()
const nodeId = computed(() => Number(route.params.id))
const dialog = ref<'edit' | 'share' | 'users' | null>(null)
const query = ref('')
const { data, load, loading, error } = useSnapshot(async () => {
  const id = nodeId.value
  if (!Number.isSafeInteger(id) || id < 1) throw new Error('无效的节点 ID')
  const [node, grants] = await Promise.all([getNode(id), getNodeUsers(id)])
  const direct = new Set(grants.user_ids)
  const group = new Set(grants.group_user_ids)
  const users = grants.users
    .filter(u => direct.has(u.id) || group.has(u.id))
    .map(u => ({ ...u, source: [direct.has(u.id) && '直接授权', group.has(u.id) && '权限组'].filter(Boolean).join('、') }))
  return { node, users }
})
const node = computed(() => data.value?.node)
const users = computed(() => data.value?.users.filter(u => u.username.toLowerCase().includes(query.value.trim().toLowerCase())) ?? [])
const columns: Column[] = [
  { key: 'username', label: '用户' },
  { key: 'status', label: '账户状态' },
  { key: 'source', label: '授权方式' },
  { key: 'traffic', label: '账户已用流量', align: 'right' },
]

const trendCardRef = ref<InstanceType<typeof TrafficTrendCard> | null>(null)
const errorVisible = ref(true)
let dismissedError = ''

// Polling keeps retrying after a failure, so a dismissed banner stays dismissed
// while the same error repeats; a different message shows it again.
watch(error, (message) => {
  if (message && message !== dismissedError) errorVisible.value = true
})

watch(nodeId, () => {
  dialog.value = null
  query.value = ''
  data.value = null
  dismissedError = ''
  void load()
}, { immediate: true })

// Status, grants and account traffic have no other refresh path here. Keep them
// in sync in the background, but never under an open dialog whose form was
// initialised from the current snapshot.
usePolling(() => (dialog.value ? Promise.resolve() : load({ background: true })), 10_000, { immediate: false })

function traffic(params: TrafficQueryParams) {
  return request<TrafficSeries>(`/api/nodes/${nodeId.value}/traffic`, { query: { ...params } })
}

function dismissError() {
  dismissedError = error.value
  errorVisible.value = false
}

function refresh() {
  errorVisible.value = true
  return Promise.allSettled([load(), trendCardRef.value?.refresh() ?? Promise.resolve()])
}

function saved() {
  dialog.value = null
  void load()
}
</script>

<template>
  <section class="page">
    <ResourceHeader
      :title="node?.name ?? '节点详情'"
      back-to="/nodes"
      back-label="返回节点列表"
      :icon="Waypoints"
    >
      <template #status>
        <StatusBadge
          v-if="node"
          :tone="node.status === 'active' ? 'success' : 'muted'"
          :label="node.status === 'active' ? '已启用' : '已停用'"
        />
      </template>
      <template #meta>
        <template v-if="node">
          <RouterLink :to="`/servers/${node.server_id}`">
            {{ node.server.name }}
          </RouterLink>
          <span>{{ protocolShortLabel(node.protocol) }}</span>
          <span class="mono">{{ node.address || node.server.ip || node.server.observed_ip || '—' }}:{{ node.port }}</span>
          <span>{{ node.rate }}× 计费</span>
          <span>{{ node.routing_ruleset?.name || '直连' }}</span>
        </template>
      </template>
      <template #actions>
        <button
          type="button"
          class="btn secondary"
          :disabled="loading"
          @click="refresh"
        >
          <RefreshCw
            :size="14"
            :class="{ spin: loading }"
            aria-hidden="true"
          />
          刷新
        </button>
        <template v-if="node">
          <button
            class="btn secondary"
            @click="dialog = 'share'"
          >
            <QrCode :size="14" /> 分享
          </button>
          <button
            class="btn secondary"
            @click="dialog = 'edit'"
          >
            <Pencil :size="14" /> 编辑
          </button>
          <button
            class="btn"
            @click="dialog = 'users'"
          >
            <Users :size="14" /> 管理授权
          </button>
        </template>
      </template>
    </ResourceHeader>
    <ErrorBanner
      v-if="error && errorVisible"
      :message="error"
      @dismiss="dismissError"
    />
    <LoadingSpinner v-if="loading && !data" />
    <div
      v-if="node"
      :key="node.id"
    >
      <NodeHealthPanel
        :node-id="node.id"
        :enabled="node.status === 'active'"
      />
      <NodeSpeed
        :node-id="node.id"
        :enabled="node.status === 'active'"
      />
      <LiveConnections :node-id="node.id" />
      <TrafficTrendCard
        ref="trendCardRef"
        title="节点流量"
        subtitle="该节点所有用户合计"
        :load="traffic"
      />
      <section class="card card-flush">
        <header class="card-flush-head">
          <h2 class="card-title">
            已授权用户 · {{ data?.users.length }}
          </h2>
          <SearchInput
            v-model="query"
            placeholder="搜索用户名…"
          />
        </header>
        <DataTable
          :columns="columns"
          :rows="users"
          :row-key="row => row.id"
          max-height="440px"
          :bordered="false"
          aria-label="节点授权用户"
        >
          <template #cell-username="{ row }">
            <RouterLink :to="`/users/${row.id}`">
              {{ row.username }}
            </RouterLink>
          </template>
          <template #cell-status="{ row }">
            <StatusBadge v-bind="displayUserStatus(row)" />
          </template>
          <template #cell-traffic="{ row }">
            {{ formatBytes(row.used_bytes) }}
          </template>
          <template #empty>
            暂无匹配的授权用户
          </template>
        </DataTable>
      </section>
      <NodeUserAuthDialog
        :open="dialog === 'users'"
        :node="node"
        @close="dialog = null"
        @saved="saved"
      />
      <NodeShareDialog
        :open="dialog === 'share'"
        :node="node"
        @close="dialog = null"
      />
      <NodeFormDialog
        :open="dialog === 'edit'"
        :node="node"
        @close="dialog = null"
        @saved="saved"
      />
    </div>
  </section>
</template>

<style scoped>
.spin {
  animation: spin 0.8s linear infinite;
}

@keyframes spin {
  to {
    transform: rotate(360deg);
  }
}
</style>
