<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Pencil, RefreshCw, RotateCcw } from 'lucide-vue-next'
import {
  getCustomNodeEntries,
  refreshCustomNode,
  resetCustomNodeEntry,
} from '@/api/customNodes'
import { errorMessage } from '@/api/http'
import type {
  CustomNode,
  CustomNodeEntries,
  CustomNodeEntry,
  CustomNodeTraffic,
} from '@/api/types'
import CustomNodeEntryEditDialog from '@/components/CustomNodeEntryEditDialog.vue'
import DataTable, { type Column } from '@/components/DataTable.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import ModalDialog from '@/components/ModalDialog.vue'
import ProgressBar from '@/components/ProgressBar.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import { useToastStore } from '@/stores/toast'
import {
  formatBytes,
  formatDate,
  formatDateTime,
  formatRemaining,
} from '@/utils/format'

const props = withDefaults(
  defineProps<{
    open: boolean
    node?: CustomNode | null
    /** When true the dialog force-refreshes the subscription on open. */
    refreshOnOpen?: boolean
  }>(),
  { node: null, refreshOnOpen: false },
)

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'refreshed'): void
}>()

const toast = useToastStore()

type EntryRow = CustomNodeEntry & { row_key: string }

const columns: Column[] = [
  { key: 'name', label: '名称', width: '32%' },
  { key: 'type', label: '协议', width: '96px' },
  { key: 'server', label: '服务器' },
  { key: 'port', label: '端口', width: '76px', align: 'right' },
  { key: 'actions', label: '操作', width: '84px', align: 'right' },
]

const result = ref<CustomNodeEntries | null>(null)
const loading = ref(false)
const refreshing = ref(false)
const error = ref('')
const editTarget = ref<CustomNodeEntry | null>(null)
const resettingKey = ref('')

/**
 * Request sequences: `requestSeq` invalidates stale result writes; the flag
 * seqs keep each busy flag owned by exactly one in-flight flow (doRefresh's
 * fallback loadEntries bumps requestSeq but must not abandon its own
 * refreshing flag). Closing the dialog bumps all of them so a late response
 * can neither write stale rows nor resurrect busy flags.
 */
let requestSeq = 0
let loadingSeq = 0
let refreshSeq = 0

const isSubscription = computed(() => props.node?.source_type === 'subscription')
const notFetched = computed(
  () => isSubscription.value && result.value !== null && !result.value.has_cache,
)
const traffic = computed<CustomNodeTraffic | null>(() =>
  isSubscription.value && result.value?.has_cache ? result.value.traffic : null,
)

function trafficPercent(info: CustomNodeTraffic): number {
  if (info.total_bytes <= 0) return 0
  return Math.min(100, (info.used_bytes / info.total_bytes) * 100)
}

function isExpired(iso: string | null): boolean {
  if (!iso) return false
  const ms = new Date(iso).getTime()
  return !Number.isNaN(ms) && ms <= Date.now()
}

// DataTable forbids index keys; key by stable entry_key plus occurrence count
// so editing name/server never remounts rows.
const entryRows = computed<EntryRow[]>(() => {
  const seen = new Map<string, number>()
  return (result.value?.entries ?? []).map((entry) => {
    const count = (seen.get(entry.key) ?? 0) + 1
    seen.set(entry.key, count)
    return { ...entry, row_key: count > 1 ? `${entry.key}#${count}` : entry.key }
  })
})

const subtitle = computed(() => {
  const countSuffix =
    result.value && (!isSubscription.value || result.value.has_cache)
      ? ` · 共 ${entryRows.value.length} 条`
      : ''
  if (!isSubscription.value) return `分享链接 · 本地解析，不联网${countSuffix}`
  return result.value?.has_cache
    ? `上游订阅 · 缓存于 ${formatDateTime(result.value.fetched_at)}${countSuffix}`
    : '上游订阅 · 尚未拉取'
})

async function loadEntries(preserveError = false) {
  const node = props.node
  if (!node) return
  const seq = ++requestSeq
  const flagSeq = ++loadingSeq
  loading.value = true
  if (!preserveError) error.value = ''
  try {
    const entries = await getCustomNodeEntries(node.id)
    if (seq !== requestSeq || !props.open) return
    result.value = entries
  } catch (err) {
    if (seq !== requestSeq || !props.open) return
    error.value = errorMessage(err)
  } finally {
    if (flagSeq === loadingSeq) loading.value = false
  }
}

async function doRefresh() {
  const node = props.node
  if (!node) return
  const seq = ++requestSeq
  const flagSeq = ++refreshSeq
  refreshing.value = true
  error.value = ''
  try {
    const entries = await refreshCustomNode(node.id)
    if (seq !== requestSeq || !props.open) return
    result.value = entries
    emit('refreshed')
  } catch (err) {
    if (seq !== requestSeq || !props.open) return
    error.value = errorMessage(err)
    // A failed refresh keeps the old cache: show it without discarding the
    // refresh error, so the admin sees why the upstream fetch failed.
    if (result.value === null) await loadEntries(true)
  } finally {
    if (flagSeq === refreshSeq) refreshing.value = false
  }
}

function applyUpdatedEntry(updated: CustomNodeEntry) {
  if (!result.value) return
  const nameOverride = updated.name !== updated.original_name ? updated.name : ''
  const serverOverride = updated.server !== updated.original_server ? updated.server : ''
  result.value = {
    ...result.value,
    entries: result.value.entries.map((item) => {
      if (item.key !== updated.key) return item
      return {
        ...item,
        name: nameOverride || item.original_name,
        server: serverOverride || item.original_server,
        has_override: updated.has_override,
      }
    }),
  }
  toast.show(updated.has_override ? '线路覆盖已保存' : '已恢复默认配置')
}

async function resetRow(row: EntryRow) {
  const node = props.node
  if (!node || resettingKey.value) return
  const seq = ++requestSeq
  resettingKey.value = row.key
  error.value = ''
  try {
    await resetCustomNodeEntry(node.id, row.key)
    if (seq !== requestSeq || !props.open) return
    applyUpdatedEntry({
      ...row,
      name: row.original_name,
      server: row.original_server,
      has_override: false,
    })
  } catch (err) {
    if (seq !== requestSeq || !props.open) return
    error.value = errorMessage(err)
  } finally {
    if (seq === requestSeq) resettingKey.value = ''
  }
}

watch(
  () => props.open,
  (open) => {
    if (!open) {
      // Invalidate every in-flight request and clear the busy flags so a late
      // response cannot render into a closed dialog.
      requestSeq += 1
      loadingSeq += 1
      refreshSeq += 1
      loading.value = false
      refreshing.value = false
      resettingKey.value = ''
      editTarget.value = null
      return
    }
    result.value = null
    error.value = ''
    editTarget.value = null
    if (props.refreshOnOpen) void doRefresh()
    else void loadEntries()
  },
)
</script>

<template>
  <ModalDialog
    :open="props.open"
    :title="`节点列表 · ${props.node?.name ?? ''}`"
    :subtitle="subtitle"
    :width="920"
    @close="emit('close')"
  >
    <ErrorBanner
      :message="error"
      @dismiss="error = ''"
    />

    <div
      v-if="loading || (refreshing && result === null)"
      class="loading"
    >
      <LoadingSpinner />
    </div>

    <template v-else-if="notFetched">
      <EmptyState
        title="未拉取，请先更新订阅"
        hint="查看节点不会触发上游请求；点击“更新订阅”强制拉取并刷新缓存。"
      />
    </template>

    <template v-else>
      <div
        v-if="traffic"
        class="traffic-banner"
      >
        <div class="traffic-top">
          <div class="traffic-usage">
            <span class="traffic-label">上游流量</span>
            <strong class="num">
              {{ formatBytes(traffic.used_bytes) }}
              <template v-if="traffic.total_bytes > 0">
                / {{ formatBytes(traffic.total_bytes) }}
              </template>
            </strong>
            <span
              v-if="traffic.total_bytes === 0"
              class="chip"
            >不限流量</span>
          </div>
          <div class="traffic-meta num">
            <span>↑ {{ formatBytes(traffic.upload_bytes) }}</span>
            <span>↓ {{ formatBytes(traffic.download_bytes) }}</span>
            <span
              v-if="traffic.expires_at"
              class="traffic-expiry"
              :class="{ expired: isExpired(traffic.expires_at) }"
              :title="formatDateTime(traffic.expires_at)"
            >
              到期 {{ formatDate(traffic.expires_at) }} · {{ formatRemaining(traffic.expires_at) }}
            </span>
            <span
              v-else
              class="traffic-expiry"
            >
              永不过期
            </span>
          </div>
        </div>
        <ProgressBar
          v-if="traffic.total_bytes > 0"
          :percent="trafficPercent(traffic)"
        />
      </div>

      <DataTable
        :columns="columns"
        :rows="entryRows"
        :row-key="(row) => row.row_key"
        min-width="640px"
        max-height="min(56dvh, 540px)"
        aria-label="自定义节点条目"
      >
        <template #cell-name="{ row }">
          <div class="entry-cell">
            <div class="entry-main">
              <span class="entry-name">{{ row.name || '—' }}</span>
              <span
                v-if="row.has_override"
                class="chip override-chip"
              >已修改</span>
            </div>
            <span
              v-if="row.name !== row.original_name"
              class="entry-orig"
            >
              原：{{ row.original_name }}
            </span>
          </div>
        </template>
        <template #cell-type="{ row }">
          <span class="chip">{{ row.type }}</span>
        </template>
        <template #cell-server="{ row }">
          <div class="entry-cell">
            <span class="mono entry-server">{{ row.server || '—' }}</span>
            <span
              v-if="row.server !== row.original_server"
              class="mono entry-orig"
            >
              原：{{ row.original_server }}
            </span>
          </div>
        </template>
        <template #cell-port="{ row }">
          <span class="mono entry-port">{{ row.port }}</span>
        </template>
        <template #cell-actions="{ row }">
          <div class="entry-actions">
            <button
              type="button"
              class="entry-icon-btn"
              title="编辑名称与 IP"
              :aria-label="`编辑线路 ${row.name}`"
              @click="editTarget = row"
            >
              <Pencil :size="13" />
            </button>
            <button
              v-if="row.has_override"
              type="button"
              class="entry-icon-btn"
              title="恢复默认"
              :aria-label="`恢复线路 ${row.name} 默认值`"
              :disabled="resettingKey === row.key"
              @click="resetRow(row)"
            >
              <LoadingSpinner
                v-if="resettingKey === row.key"
                size="sm"
              />
              <RotateCcw
                v-else
                :size="13"
              />
            </button>
          </div>
        </template>
        <template #empty>
          {{ isSubscription ? '订阅已缓存但未解析出节点' : '未解析出节点' }}
        </template>
      </DataTable>

      <div
        v-if="result?.skipped && result.skipped.length > 0"
        class="skipped"
        role="alert"
      >
        <strong>以下条目无法解析，已被跳过（不影响其余节点）：</strong>
        <ul>
          <li
            v-for="(item, index) in result.skipped"
            :key="`${index}-${item}`"
            class="mono"
          >
            {{ item }}
          </li>
        </ul>
      </div>
    </template>

    <template #footer>
      <button
        type="button"
        class="btn secondary"
        @click="emit('close')"
      >
        关闭
      </button>
      <button
        v-if="isSubscription"
        type="button"
        class="btn"
        :class="{ 'is-loading': refreshing }"
        :disabled="refreshing"
        @click="doRefresh"
      >
        <LoadingSpinner
          v-if="refreshing"
          size="sm"
        />
        <RefreshCw
          v-else
          :size="15"
        />
        {{ refreshing ? '更新中…' : '更新订阅' }}
      </button>
    </template>

    <CustomNodeEntryEditDialog
      :open="editTarget !== null"
      :custom-node-id="props.node?.id ?? null"
      :entry="editTarget"
      @close="editTarget = null"
      @saved="applyUpdatedEntry"
    />
  </ModalDialog>
</template>

<style scoped>
.loading {
  display: flex;
  justify-content: center;
  padding: var(--spacing-xl) 0;
}

.traffic-banner {
  display: flex;
  flex-direction: column;
  gap: var(--spacing-sm);
  margin-bottom: var(--spacing-md);
  padding: 12px 14px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-surface-muted);
}

.traffic-top {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px 16px;
}

.traffic-usage {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-size: var(--font-size-sm);
}

.traffic-label {
  color: var(--color-text-secondary);
}

.traffic-meta {
  display: inline-flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px 12px;
  color: var(--color-text-secondary);
  font-size: var(--font-size-xs);
}

.traffic-expiry.expired {
  color: var(--color-danger);
  font-weight: 550;
}

.entry-cell {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.entry-main {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.entry-name {
  overflow-wrap: anywhere;
}

.override-chip {
  flex: none;
  border-color: var(--color-accent-border);
  background: var(--color-accent-soft);
  color: var(--color-accent);
}

.entry-server {
  overflow-wrap: anywhere;
  word-break: break-all;
}

.entry-orig {
  color: var(--color-text-secondary);
  font-size: var(--font-size-xs);
  overflow-wrap: anywhere;
}

.entry-port {
  white-space: nowrap;
}

.entry-actions {
  display: inline-flex;
  align-items: center;
  justify-content: flex-end;
  gap: 2px;
}

.entry-icon-btn {
  display: inline-grid;
  width: 26px;
  height: 26px;
  place-items: center;
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-secondary);
  cursor: pointer;
}

.entry-icon-btn:hover:not(:disabled) {
  background: var(--color-sunken);
  color: var(--color-text);
}

.entry-icon-btn:focus-visible {
  outline: 2px solid var(--color-focus-ring);
  outline-offset: 1px;
}

.entry-icon-btn:disabled {
  opacity: 0.52;
  cursor: not-allowed;
}

.skipped {
  display: flex;
  flex-direction: column;
  gap: var(--spacing-sm);
  margin-top: var(--spacing-md);
  padding: var(--spacing-md);
  border: 1px solid var(--color-warning-border);
  border-radius: var(--radius-md);
  background: var(--color-warning-soft);
  color: var(--color-warning);
  font-size: var(--font-size-sm);
}

.skipped ul {
  margin: 0;
  padding-left: var(--spacing-lg);
  color: var(--color-text);
}

.skipped li {
  word-break: break-all;
}
</style>
