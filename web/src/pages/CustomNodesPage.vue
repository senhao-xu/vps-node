<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import {
  Eye,
  Link2,
  Pencil,
  Plus,
  QrCode,
  RefreshCw,
  Trash2,
  Waypoints,
  X,
} from 'lucide-vue-next'
import { deleteCustomNode, listCustomNodes, updateCustomNode } from '@/api/customNodes'
import { errorMessage } from '@/api/http'
import type { CustomNode, CustomNodeTraffic, NodeStatus } from '@/api/types'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import CustomNodeFormDialog from '@/components/CustomNodeFormDialog.vue'
import CustomNodeNodesDialog from '@/components/CustomNodeNodesDialog.vue'
import CustomNodeShareDialog from '@/components/CustomNodeShareDialog.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import ProgressBar from '@/components/ProgressBar.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import SearchInput from '@/components/ui/SearchInput.vue'
import ToggleSwitch from '@/components/ui/ToggleSwitch.vue'
import { useToastStore } from '@/stores/toast'
import { formatAutoRefreshInterval } from '@/utils/customNodeAutoRefresh'
import {
  formatBytes,
  formatDate,
  formatDateTime,
  formatRelative,
  formatRemaining,
} from '@/utils/format'
import { customNodeSourceLabel } from '@/utils/labels'

const toast = useToastStore()

const items = ref<CustomNode[]>([])
const loading = ref(false)
const error = ref('')

const query = ref('')
const statusFilter = ref<NodeStatus | ''>('')

const showCreate = ref(false)
const editTarget = ref<CustomNode | null>(null)
const deleteTarget = ref<CustomNode | null>(null)
const deleting = ref(false)
const statusUpdatingId = ref<number | null>(null)

const viewTarget = ref<CustomNode | null>(null)
const viewRefreshOnOpen = ref(false)
const shareTarget = ref<CustomNode | null>(null)

const statusOptions: Array<{ value: NodeStatus | ''; label: string }> = [
  { value: '', label: '全部' },
  { value: 'active', label: '启用' },
  { value: 'disabled', label: '停用' },
]

function statusCount(val: NodeStatus | ''): number {
  if (!val) return items.value.length
  return items.value.filter((i) => i.status === val).length
}

const filteredItems = computed(() => {
  const q = query.value.trim().toLowerCase()
  return items.value.filter((item) => {
    if (statusFilter.value && item.status !== statusFilter.value) return false
    if (q && !item.name.toLowerCase().includes(q)) return false
    return true
  })
})

function openNodes(row: CustomNode, refresh: boolean) {
  viewRefreshOnOpen.value = refresh
  viewTarget.value = row
}

function trafficPercent(info: CustomNodeTraffic): number {
  if (info.total_bytes <= 0) return 0
  return Math.min(100, (info.used_bytes / info.total_bytes) * 100)
}

function isExpired(iso: string | null): boolean {
  if (!iso) return false
  const ms = new Date(iso).getTime()
  return !Number.isNaN(ms) && ms <= Date.now()
}

async function load() {
  loading.value = true
  error.value = ''
  try {
    const result = await listCustomNodes()
    items.value = result.items
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    loading.value = false
  }
}

async function toggleStatus(node: CustomNode) {
  const next: NodeStatus = node.status === 'active' ? 'disabled' : 'active'
  statusUpdatingId.value = node.id
  error.value = ''
  try {
    await updateCustomNode(node.id, { status: next })
    toast.show(`${node.name} 已${next === 'active' ? '启用' : '停用'}`)
    await load()
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    statusUpdatingId.value = null
  }
}

async function confirmDelete() {
  const target = deleteTarget.value
  if (!target) return
  deleting.value = true
  error.value = ''
  try {
    await deleteCustomNode(target.id)
    deleteTarget.value = null
    toast.show('自定义节点已删除')
    await load()
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    deleting.value = false
  }
}

onMounted(() => {
  void load()
})
</script>

<template>
  <section class="page">
    <PageHeader
      title="自定义节点"
      :subtitle="`共 ${items.length} 个来源 · 引入外部订阅或单个节点，可作为链式出口或直接分发给用户`"
    >
      <template #actions>
        <button
          type="button"
          class="btn"
          @click="showCreate = true"
        >
          <Plus :size="14" />
          添加
        </button>
      </template>
    </PageHeader>

    <ErrorBanner
      :message="error"
      @dismiss="error = ''"
    />

    <div class="table-toolbar">
      <SearchInput
        v-model="query"
        placeholder="按名称搜索…"
      />
      <div
        class="pill-group"
        role="group"
        aria-label="状态筛选"
      >
        <button
          v-for="opt in statusOptions"
          :key="opt.value"
          type="button"
          class="pill-btn"
          :class="{ active: statusFilter === opt.value }"
          @click="statusFilter = opt.value"
        >
          <span>{{ opt.label }}</span>
          <span class="pill-count">{{ statusCount(opt.value) }}</span>
        </button>
      </div>
      <button
        v-if="statusFilter || query"
        type="button"
        class="btn ghost small"
        @click="statusFilter = ''; query = ''"
      >
        <X :size="13" />
        重置
      </button>
    </div>

    <div
      v-if="loading && items.length === 0"
      class="cn-grid"
    >
      <div
        v-for="n in 3"
        :key="n"
        class="card cn-card"
      >
        <span class="skeleton cn-skel" />
      </div>
    </div>

    <div
      v-else
      class="cn-grid"
    >
      <article
        v-for="item in filteredItems"
        :key="item.id"
        class="card cn-card"
        :class="{ muted: item.status !== 'active' }"
      >
        <div class="cn-hd">
          <div class="cn-ic">
            <Link2
              v-if="item.source_type === 'subscription'"
              :size="16"
            />
            <Waypoints
              v-else
              :size="16"
            />
          </div>
          <div class="cn-copy">
            <button
              type="button"
              class="cn-name"
              @click="openNodes(item, false)"
            >
              {{ item.name }}
            </button>
            <p class="cn-sub">
              {{ customNodeSourceLabel(item.source_type) }} · 创建于 {{ formatDateTime(item.created_at) }}
            </p>
          </div>
          <ToggleSwitch
            :model-value="item.status === 'active'"
            :disabled="statusUpdatingId === item.id"
            :label="`${item.status === 'active' ? '禁用' : '启用'}自定义节点 ${item.name}`"
            @update:model-value="toggleStatus(item)"
          />
        </div>

        <div class="cn-meta-row">
          <span
            v-if="item.source_type === 'subscription'"
            class="chip"
          >
            {{ item.has_cache ? `已缓存 · ${formatRelative(item.fetched_at)}` : '尚未拉取' }}
          </span>
          <span
            v-else
            class="chip"
          >
            静态配置
          </span>
          <span
            v-if="item.source_type === 'subscription' && item.auto_refresh_enabled"
            class="chip"
          >
            自动更新 · 每 {{ formatAutoRefreshInterval(item.auto_refresh_interval_minutes) }}
          </span>
          <span
            v-if="item.user_agent"
            class="chip mono"
          >
            UA: {{ item.user_agent }}
          </span>
        </div>

        <div
          v-if="item.source_type === 'subscription' && item.traffic"
          class="cn-traffic"
        >
          <div class="cn-traffic-head">
            <span class="cn-traffic-used num">
              已用 <strong>{{ formatBytes(item.traffic.used_bytes) }}</strong>
              <template v-if="item.traffic.total_bytes > 0">
                / {{ formatBytes(item.traffic.total_bytes) }}
              </template>
              <template v-else>
                · 不限流量
              </template>
            </span>
            <span
              v-if="item.traffic.expires_at"
              class="cn-traffic-expiry num"
              :class="{ expired: isExpired(item.traffic.expires_at) }"
              :title="`到期时间：${formatDateTime(item.traffic.expires_at)}`"
            >
              {{ formatRemaining(item.traffic.expires_at) }}
            </span>
          </div>
          <ProgressBar
            v-if="item.traffic.total_bytes > 0"
            :percent="trafficPercent(item.traffic)"
            compact
          />
          <div class="cn-traffic-sub num">
            <span>↑ {{ formatBytes(item.traffic.upload_bytes) }} · ↓ {{ formatBytes(item.traffic.download_bytes) }}</span>
            <span v-if="item.traffic.expires_at">{{ formatDate(item.traffic.expires_at) }}</span>
          </div>
        </div>

        <div class="cn-ft">
          <button
            type="button"
            class="btn ghost small"
            @click="openNodes(item, false)"
          >
            <Eye :size="13" />
            查看线路
          </button>
          <button
            v-if="item.source_type === 'subscription'"
            type="button"
            class="btn ghost small"
            @click="openNodes(item, true)"
          >
            <RefreshCw :size="13" />
            刷新
          </button>
          <div class="cn-ft-right">
            <button
              type="button"
              class="icon-btn"
              title="分享"
              :aria-label="`分享 ${item.name}`"
              @click="shareTarget = item"
            >
              <QrCode :size="14" />
            </button>
            <button
              type="button"
              class="icon-btn"
              title="编辑"
              :aria-label="`编辑 ${item.name}`"
              @click="editTarget = item"
            >
              <Pencil :size="14" />
            </button>
            <button
              type="button"
              class="icon-btn danger"
              title="删除"
              :aria-label="`删除 ${item.name}`"
              @click="deleteTarget = item"
            >
              <Trash2 :size="14" />
            </button>
          </div>
        </div>
      </article>

      <div
        v-if="filteredItems.length === 0 && (query || statusFilter)"
        class="card cn-card cn-empty"
      >
        <span>没有符合筛选条件的自定义节点</span>
      </div>

      <button
        type="button"
        class="card cn-card cn-add"
        @click="showCreate = true"
      >
        <Plus :size="20" />
        <span>添加订阅或单节点</span>
      </button>
    </div>

    <CustomNodeFormDialog
      :open="showCreate"
      @close="showCreate = false"
      @saved="load"
    />
    <CustomNodeFormDialog
      :open="editTarget !== null"
      :node="editTarget"
      @close="editTarget = null"
      @saved="load"
    />
    <CustomNodeNodesDialog
      :open="viewTarget !== null"
      :node="viewTarget"
      :refresh-on-open="viewRefreshOnOpen"
      @close="viewTarget = null"
      @refreshed="load"
    />
    <CustomNodeShareDialog
      :open="shareTarget !== null"
      :node="shareTarget"
      @close="shareTarget = null"
    />
    <ConfirmDialog
      :open="deleteTarget !== null"
      title="删除自定义节点"
      :message="`确定删除自定义节点「${deleteTarget?.name ?? ''}」吗？\n将同时移除所有用户对该节点的授权，订阅立即不再包含它。`"
      danger
      confirm-text="删除"
      :loading="deleting"
      @cancel="deleteTarget = null"
      @confirm="confirmDelete"
    />
  </section>
</template>

<style scoped>
.cn-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(320px, 1fr));
  gap: 14px;
}

.cn-grid > .card + .card {
  margin-top: 0;
}

.cn-card {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.cn-card.muted {
  opacity: 0.62;
}

.cn-skel {
  display: block;
  height: 120px;
}

.cn-hd {
  display: flex;
  align-items: center;
  gap: 11px;
}

.cn-ic {
  display: grid;
  width: 34px;
  height: 34px;
  flex: none;
  place-items: center;
  border-radius: 9px;
  background: var(--color-sunken);
  color: var(--color-text-ink-2);
}

.cn-copy {
  flex: 1;
  min-width: 0;
}

.cn-name {
  padding: 0;
  border: 0;
  background: none;
  color: var(--color-text);
  font-size: 14px;
  font-weight: 630;
  text-align: left;
  cursor: pointer;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 100%;
  display: block;
}

.cn-name:hover {
  color: var(--color-accent);
}

.cn-sub {
  margin: 2px 0 0;
  font-size: 12px;
  color: var(--color-text-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cn-meta-row {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.cn-traffic {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 9px 11px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-surface-muted);
}

.cn-traffic-head,
.cn-traffic-sub {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.cn-traffic-used {
  font-size: 12px;
  color: var(--color-text-ink-2);
}

.cn-traffic-expiry {
  font-size: 11.5px;
  color: var(--color-text-secondary);
  white-space: nowrap;
}

.cn-traffic-expiry.expired {
  color: var(--color-danger);
  font-weight: 550;
}

.cn-traffic-sub {
  font-size: 11.5px;
  color: var(--color-text-secondary);
}

.cn-ft {
  display: flex;
  align-items: center;
  gap: 4px;
  margin-top: auto;
  padding-top: 10px;
  border-top: 1px dashed var(--color-border);
}

.cn-ft-right {
  margin-left: auto;
  display: inline-flex;
  gap: 2px;
}

.icon-btn {
  display: inline-grid;
  width: 26px;
  height: 26px;
  place-items: center;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: var(--color-text-secondary);
  cursor: pointer;
}

.icon-btn:hover {
  background: var(--color-sunken);
  color: var(--color-text);
}

.icon-btn.danger:hover {
  background: var(--color-danger-soft);
  color: var(--color-danger);
}

.cn-empty {
  align-items: center;
  justify-content: center;
  min-height: 158px;
  color: var(--color-text-secondary);
  font-size: 13px;
}

.cn-add {
  align-items: center;
  justify-content: center;
  min-height: 158px;
  border-style: dashed;
  background: transparent;
  color: var(--color-text-secondary);
  box-shadow: none;
  cursor: pointer;
  font-weight: 550;
}

.cn-add:hover {
  border-color: var(--color-text-faint);
  color: var(--color-text);
  background: var(--color-surface);
}
</style>
