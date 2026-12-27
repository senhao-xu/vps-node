<script setup lang="ts">
import { computed, ref } from 'vue'
import type { DashboardUserTrafficItem } from '@/api/types'
import RankList, { type RankListItem } from '@/components/RankList.vue'
import SegmentedControl from '@/components/ui/SegmentedControl.vue'
import { avatarColor, nameInitials } from '@/utils/avatar'
import { formatBytes } from '@/utils/format'

const props = defineProps<{
  items: DashboardUserTrafficItem[]
  loading: boolean
}>()

const emit = defineEmits<{
  (e: 'select', item: RankListItem): void
}>()

const RANK_LIMIT = 8

const rankMode = ref<'users' | 'nodes'>('users')
const rankModeOptions: Array<{ value: 'users' | 'nodes'; label: string }> = [
  { value: 'users', label: '用户' },
  { value: 'nodes', label: '节点' },
]

const userRankItems = computed<RankListItem[]>(() => {
  const users = props.items.filter((item) => item.total_bytes > 0)
  const sorted = users.slice().sort((a, b) => b.total_bytes - a.total_bytes || a.user_id - b.user_id).slice(0, RANK_LIMIT)
  const topMax = sorted[0]?.total_bytes ?? 1
  return sorted.map((item) => ({
    key: item.user_id,
    name: item.username,
    sub: item.transfer_enable > 0 ? `配额 ${formatBytes(item.transfer_enable)}` : '不限配额',
    value: formatBytes(item.total_bytes),
    percent: (item.total_bytes / topMax) * 100,
    uploadRatio: item.total_bytes > 0 ? (item.upload_bytes / item.total_bytes) * 100 : 0,
    to: `/users/${item.user_id}`,
    avatarText: nameInitials(item.username),
    avatarBg: avatarColor(item.user_id),
  }))
})

const nodeRankItems = computed<RankListItem[]>(() => {
  const byNode = new Map<number, { name: string; server: string; up: number; down: number; total: number }>()
  for (const user of props.items) {
    for (const node of user.nodes) {
      const existing = byNode.get(node.node_id)
      if (existing) {
        existing.up += node.upload_bytes
        existing.down += node.download_bytes
        existing.total += node.total_bytes
      } else {
        byNode.set(node.node_id, {
          name: node.node_name,
          server: node.server_name,
          up: node.upload_bytes,
          down: node.download_bytes,
          total: node.total_bytes,
        })
      }
    }
  }
  const sorted = [...byNode.entries()]
    .filter(([, entry]) => entry.total > 0)
    .sort((a, b) => b[1].total - a[1].total || a[0] - b[0])
    .slice(0, RANK_LIMIT)
  const topMax = sorted[0]?.[1].total ?? 1
  return sorted.map(([nodeId, entry]) => ({
    key: nodeId,
    to: `/nodes/${nodeId}`,
    name: entry.name,
    sub: entry.server,
    value: formatBytes(entry.total),
    percent: (entry.total / topMax) * 100,
    uploadRatio: entry.total > 0 ? (entry.up / entry.total) * 100 : 0,
  }))
})

const activeRankItems = computed(() => (rankMode.value === 'users' ? userRankItems.value : nodeRankItems.value))

const emptyText = computed(() => (rankMode.value === 'users' ? '该范围内暂无用户流量' : '该范围内暂无节点流量'))

function onSelect(item: RankListItem) {
  emit('select', item)
}
</script>

<template>
  <section
    class="card rank-card"
    aria-labelledby="rank-title"
  >
    <div class="card-head panel-head">
      <div class="panel-head-left">
        <h2
          id="rank-title"
          class="card-title"
        >
          流量排行
        </h2>
        <span
          v-if="activeRankItems.length > 0"
          class="rank-legend-inline"
        >
          <span><i class="swatch-down" />下载</span>
          <span><i class="swatch-up" />上传</span>
        </span>
      </div>
      <SegmentedControl
        v-model="rankMode"
        :items="rankModeOptions"
        aria-label="排行维度"
      />
    </div>
    <RankList
      :items="activeRankItems"
      :loading="loading"
      :empty-text="emptyText"
      @select="onSelect"
    />
  </section>
</template>

<style scoped>
.rank-card {
  display: flex;
  flex-direction: column;
}

.rank-legend-inline {
  display: inline-flex;
  align-items: center;
  gap: 10px;
  font-size: 11px;
  color: var(--color-text-secondary);
}

.rank-legend-inline span {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

.swatch-down,
.swatch-up {
  display: inline-block;
  width: 10px;
  height: 3px;
  border-radius: 2px;
}

.swatch-down {
  background: var(--color-chart-down);
}

.swatch-up {
  background: var(--color-chart-up);
}
</style>
