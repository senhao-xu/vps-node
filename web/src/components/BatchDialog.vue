<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { request, errorMessage } from '@/api/http'
import { formatBytes } from '@/utils/format'
import ErrorBanner from '@/components/ErrorBanner.vue'
import ModalDialog from '@/components/ModalDialog.vue'

type Preview = {
  impact: {
    users: number[] | null
    nodes: number[] | null
    groups: number[] | null
    servers: number[] | null
    rules: number[] | null
    skipped: { id: number; name: string; reason: string }[] | null
    lost: string[] | null
    missing: number[]
    unchanged: number
    unlimited: number
    used: number
    group_managed: number
  }
  connections: number
  waiting: number
  partial: number
}

const props = defineProps<{
  scope: 'nodes' | 'users'
  ids: number[]
  action: 'active' | 'disabled' | 'delete' | 'rate' | 'group' | 'extend' | 'reset-traffic'
  groupId?: string
  title: string
  subtitle: string
  loading: boolean
  confirmText: string
  submitError?: string
}>()
const emit = defineEmits<{ close: []; confirm: []; clearError: [] }>()
const preview = ref<Preview>()
const impact = computed(() => preview.value?.impact)
const error = ref('')
const retry = ref(0)
const ready = computed(() => Boolean(impact.value?.[props.scope]?.length))
const pending = computed(() => !!preview.value?.waiting)

watch(() => [props.ids.join(','), props.groupId, props.action, retry.value], (_, __, onCleanup) => {
  preview.value = undefined
  error.value = ''
  let stopped = false
  let timer: number
  onCleanup(() => {
    stopped = true
    window.clearTimeout(timer)
  })
  async function load(attempt: number) {
    try {
      const result = await request<Preview>(`/api/${props.scope}/batch-preview`, {
        method: 'POST',
        body: { ids: props.ids, action: props.action, group_id: props.groupId ? Number(props.groupId) : null },
      })
      if (stopped) return
      preview.value = result
      if (result.waiting && attempt < 5) timer = window.setTimeout(() => load(attempt + 1), 1800)
    } catch (err) {
      if (!stopped && !preview.value) error.value = errorMessage(err)
    }
  }
  if (props.ids.length) void load(0)
  else emit('close')
}, { immediate: true })
</script>

<template>
  <ModalDialog
    open
    :title="title"
    :subtitle="subtitle"
    :width="520"
    @close="!loading && emit('close')"
  >
    <ErrorBanner
      v-if="submitError"
      :message="submitError"
      @dismiss="emit('clearError')"
    />
    <slot />
    <div
      v-if="error"
      class="text-danger"
    >
      {{ error }}
      <button
        class="btn secondary small"
        @click="retry++"
      >
        重新预览
      </button>
    </div>
    <div
      v-else-if="impact && preview"
      class="impact"
    >
      <div class="counts">
        <span>用户 <b>{{ impact.users?.length ?? 0 }}</b></span>
        <span>节点 <b>{{ impact.nodes?.length ?? 0 }}</b></span>
        <span>服务器 <b>{{ impact.servers?.length ?? 0 }}</b></span>
        <span>权限组 <b>{{ impact.groups?.length ?? 0 }}</b></span>
        <span>分流规则 <b>{{ impact.rules?.length ?? 0 }}</b></span>
        <span>实时连接 <b>{{ pending || preview.partial ? (preview.connections ? '≥ ' + preview.connections : '—') : preview.connections }}</b></span>
      </div>
      <small
        v-if="pending || preview.partial"
        class="text-secondary"
      >
        {{ pending ? '部分服务器等待快照。' : '' }}{{ preview.partial ? '部分服务器离线或快照已截断。' : '' }}连接数仅含已获取的记录。
      </small>
      <p v-if="action === 'reset-traffic'">
        将清零 {{ formatBytes(impact.used) }} 已用流量
      </p>
      <p
        v-if="action === 'extend' && impact.unlimited"
        class="text-warning"
      >
        {{ impact.unlimited }} 位长期有效用户将改为限期使用
      </p>
      <p
        v-if="action === 'group' && impact.group_managed"
        class="text-warning"
      >
        {{ impact.group_managed }} 位用户的流量和限制参数会随权限组调整
      </p>
      <details
        v-if="impact.lost?.length"
        open
        class="text-danger"
      >
        <summary>{{ impact.lost.length }} 位用户将没有已启用的授权节点或自定义源</summary>
        <p>{{ impact.lost.join('、') }}</p>
      </details>
      <p v-if="impact.unchanged">
        已有 {{ impact.unchanged }} 项符合目标状态
      </p>
      <p
        v-if="impact.missing.length"
        class="text-warning"
      >
        已不存在的 ID 为 {{ impact.missing.join('、') }}
      </p>
      <p
        v-for="item in impact.skipped"
        :key="item.id"
        class="text-warning"
      >
        将跳过 {{ item.name }}（{{ item.reason }}）
      </p>
      <details v-if="ready">
        <summary>查看涉及的对象 ID</summary>
        <p
          v-for="(label, key) in { users: '用户', nodes: '节点', servers: '服务器', groups: '权限组', rules: '分流规则' }"
          :key="key"
        >
          {{ label }} {{ impact[key]?.join('、') || '—' }}
        </p>
      </details>
    </div>
    <p
      v-else
      class="text-secondary"
    >
      正在计算影响范围…
    </p>
    <template #footer>
      <button
        class="btn secondary"
        :disabled="loading"
        @click="emit('close')"
      >
        取消
      </button>
      <button
        class="btn"
        :class="{ danger: action === 'delete' || action === 'disabled' }"
        :disabled="loading || !ready"
        @click="emit('confirm')"
      >
        {{ loading ? '提交中…' : confirmText }}
      </button>
    </template>
  </ModalDialog>
</template>

<style scoped>
.impact { display: grid; gap: 12px; font-size: 13px; margin-top: 16px; overflow-wrap: anywhere; }
.counts { display: grid; grid-template-columns: repeat(2, 1fr); gap: 10px 18px; background: var(--color-sunken); border-radius: 10px; padding: 14px; }
.counts span { display: flex; justify-content: space-between; color: var(--color-text-secondary); }
.counts b { font-variant-numeric: tabular-nums; color: var(--color-text); }
summary { cursor: pointer; }
details p { margin: 6px 0; max-height: 100px; overflow: auto; }
</style>
