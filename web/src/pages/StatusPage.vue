<script setup lang="ts">
import { computed } from 'vue'
import { RouterLink } from 'vue-router'
import { Activity, Gauge, RefreshCw } from 'lucide-vue-next'
import { request } from '@/api/http'
import { usePolling } from '@/composables/usePolling'
import { useSnapshot } from '@/composables/useSnapshot'
import { formatDateTime, formatDuration } from '@/utils/format'
import { serverStatusInfo } from '@/utils/labels'
import StatusBadge from '@/components/StatusBadge.vue'

type PublicServer = {
  name: string
  region: string
  status: 'active' | 'offline'
  uptime: number
  availability: number | null
  latency_ms: number | null
}
type Status = { items: PublicServer[]; at: number }
const { data, load, loading, error } = useSnapshot(() => request<Status>('/api/public/status', { authRedirect: false }))
const online = computed(() => data.value?.items.filter(item => item.status === 'active').length ?? 0)
usePolling(load, 30000)
</script>

<template>
  <main class="status">
    <header>
      <Activity :size="24" />
      <h1>服务状态</h1>
      <RouterLink
        to="/usage"
        class="btn ghost small"
      >
        <Gauge :size="13" /> 流量查询
      </RouterLink>
      <button
        class="btn secondary small"
        :disabled="loading"
        @click="load()"
      >
        <RefreshCw :size="13" /> 刷新
      </button>
    </header>
    <section
      v-if="error || !data || !data.items.length"
      class="card"
    >
      {{ error || (loading ? '正在读取状态…' : '暂无公开服务器') }}
    </section>
    <template v-else>
      <section class="card summary">
        <span>
          <b>{{ online }}</b> / {{ data.items.length }} 台在线
        </span>
        <span class="text-secondary">更新于 {{ formatDateTime(new Date(data.at * 1000).toISOString()) }}</span>
      </section>
      <article
        v-for="item in data.items"
        :key="item.name"
        class="card server"
      >
        <div>
          <h2>{{ item.name }}</h2>
          <span v-if="item.region">{{ item.region }} · </span>
          <StatusBadge v-bind="serverStatusInfo(item.status)" />
        </div>
        <div>
          运行时间
          <strong>{{ item.uptime ? formatDuration(item.uptime) : '—' }}</strong>
        </div>
        <div>
          最近出口延迟
          <strong>{{ item.latency_ms == null ? '—' : item.latency_ms.toFixed(1) + ' ms' }}</strong>
        </div>
        <div>
          24 小时在线率
          <strong>{{ item.availability == null ? '—' : item.availability.toFixed(2) + '%' }}</strong>
          <div class="meter">
            <div :style="{ width: (item.availability ?? 0) + '%' }" />
          </div>
        </div>
      </article>
      <footer>每 30 秒更新 · 在线率按已观测到的 Agent 心跳计算</footer>
    </template>
  </main>
</template>

<style scoped>
.status {
  width: min(920px, 100% - 36px);
  margin: 0 auto;
  padding: clamp(32px, 8vh, 92px) 0;
  font-size: 13px;
  font-variant-numeric: tabular-nums;
}
header, .summary { display: flex; align-items: center; gap: 12px; flex-wrap: wrap; }
header { margin-bottom: 26px; }
header svg { color: var(--color-accent); }
h1 { margin: 0 auto 0 0; font-size: 24px; }
.summary { justify-content: space-between; }
.summary b { font-size: 34px; }
.server { display: grid; grid-template-columns: 1.6fr repeat(3, 1fr); gap: 20px; }
.server, footer { color: var(--color-text-secondary); }
.server h2, .server strong { font-size: 16px; color: var(--color-text); overflow-wrap: anywhere; }
.server h2 { margin: 0 0 6px; }
.server strong { display: block; margin-top: 6px; }
.meter { background: var(--color-sunken); margin-top: 6px; }
.meter div { height: 4px; background: var(--color-success); }
footer { margin-top: 20px; font-size: 12px; }
@media (max-width: 680px) {
  .server { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}
</style>
