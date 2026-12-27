<script setup lang="ts">
import { ChevronRight } from 'lucide-vue-next'
import type { Server as ServerItem } from '@/api/types'
import ErrorBanner from '@/components/ErrorBanner.vue'
import ProgressBar from '@/components/ProgressBar.vue'
import { regionCode } from '@/utils/avatar'
import { formatBytes } from '@/utils/format'
import { serverDisplayStatus, serverStatusInfo } from '@/utils/labels'

defineProps<{
  servers: ServerItem[]
  loading: boolean
  error: string
}>()

const emit = defineEmits<{
  (e: 'dismiss-error'): void
}>()

function serverTrafficPercent(s: ServerItem): number {
  if (s.traffic_limit_bytes <= 0) return 0
  return Math.min(100, Math.round((s.monthly_used_bytes / s.traffic_limit_bytes) * 100))
}
</script>

<template>
  <section
    class="card fleet-card"
    aria-labelledby="fleet-title"
  >
    <div class="card-head panel-head">
      <div class="panel-head-left">
        <h2
          id="fleet-title"
          class="card-title"
        >
          服务器舰队
        </h2>
        <span class="panel-sub">实时负载与月流量</span>
      </div>
      <RouterLink
        class="btn ghost small"
        to="/servers"
      >
        全部
        <ChevronRight :size="14" />
      </RouterLink>
    </div>

    <ErrorBanner
      v-if="error"
      :message="error"
      @dismiss="emit('dismiss-error')"
    />

    <div
      v-if="loading && servers.length === 0"
      class="fleet-grid"
    >
      <span
        v-for="n in 4"
        :key="n"
        class="skeleton fleet-skeleton"
      />
    </div>
    <div
      v-else-if="servers.length === 0"
      class="empty-tip"
    >
      还没有服务器，点击右上角添加
    </div>
    <div
      v-else
      class="fleet-grid"
    >
      <RouterLink
        v-for="srv in servers.slice(0, 8)"
        :key="srv.id"
        :to="`/servers/${srv.id}`"
        class="fleet-tile"
        :class="{ muted: srv.status !== 'active' }"
      >
        <div class="tile-top">
          <span class="flag-badge">{{ regionCode(srv.region, srv.name) }}</span>
          <span class="tile-name">{{ srv.name }}</span>
          <i
            class="status-dot"
            :class="serverStatusInfo(serverDisplayStatus(srv)).tone"
            :title="serverStatusInfo(serverDisplayStatus(srv)).label"
          />
        </div>
        <div class="tile-metrics">
          <div class="tile-met">
            <div class="tile-met-row">
              <span>CPU</span>
              <span class="num">{{ srv.status === 'offline' ? '—' : `${Math.round(srv.cpu_percent)}%` }}</span>
            </div>
            <ProgressBar
              :percent="srv.status === 'offline' ? 0 : srv.cpu_percent"
              compact
            />
          </div>
          <div class="tile-met">
            <div class="tile-met-row">
              <span>内存</span>
              <span class="num">{{ srv.status === 'offline' ? '—' : `${Math.round(srv.memory_percent)}%` }}</span>
            </div>
            <ProgressBar
              :percent="srv.status === 'offline' ? 0 : srv.memory_percent"
              compact
            />
          </div>
          <div class="tile-met">
            <div class="tile-met-row">
              <span>月流量</span>
              <span class="num">{{ srv.traffic_limit_bytes > 0 ? `${serverTrafficPercent(srv)}%` : formatBytes(srv.monthly_used_bytes) }}</span>
            </div>
            <ProgressBar
              :percent="srv.traffic_limit_bytes > 0 ? serverTrafficPercent(srv) : 0"
              compact
            />
          </div>
          <div class="tile-met-meta">
            <span>在线 <strong class="num">{{ srv.online_users }}</strong></span>
            <span>节点 <strong class="num">{{ srv.node_count }}</strong></span>
          </div>
        </div>
      </RouterLink>
    </div>
  </section>
</template>

<style scoped>
/* Fleet tiles */
.fleet-grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 10px;
}

.fleet-skeleton {
  height: 112px;
  border-radius: 9px;
}

.fleet-tile {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 12px;
  border: 1px solid var(--color-border);
  border-radius: 9px;
  background: var(--color-surface-muted);
  color: var(--color-text);
  transition: border-color 0.14s ease, background-color 0.14s ease, transform 0.14s ease;
}

.fleet-tile:hover {
  border-color: var(--color-border-strong);
  background: var(--color-surface);
  color: var(--color-text);
  transform: translateY(-1px);
}

.fleet-tile.muted {
  opacity: 0.62;
}

.tile-top {
  display: flex;
  align-items: center;
  gap: 7px;
  min-width: 0;
}

.tile-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  font-size: 12.5px;
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.tile-metrics {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 7px 10px;
}

.tile-met {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
}

.tile-met-row {
  display: flex;
  justify-content: space-between;
  gap: 4px;
  font-size: 11px;
  color: var(--color-text-secondary);
}

.tile-met-row .num {
  color: var(--color-text-ink-2);
}

.tile-met-meta {
  display: flex;
  flex-direction: column;
  justify-content: space-between;
  font-size: 11px;
  color: var(--color-text-secondary);
}

.tile-met-meta span {
  display: flex;
  justify-content: space-between;
}

.tile-met-meta strong {
  color: var(--color-text);
  font-weight: 600;
}

@media (max-width: 1240px) {
  .fleet-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}

@media (max-width: 560px) {
  .fleet-grid {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
