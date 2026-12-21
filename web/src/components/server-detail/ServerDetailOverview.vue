<script setup lang="ts">
import { CalendarClock } from 'lucide-vue-next'
import type { ServerDetail, TrafficQueryParams, TrafficSeries } from '@/api/types'
import CopyText from '@/components/CopyText.vue'
import ProgressBar from '@/components/ProgressBar.vue'
import ServerPublicIPRefreshButton from '@/components/ServerPublicIPRefreshButton.vue'
import ServerHy2Status from '@/components/server-detail/ServerHy2Status.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import TrafficTrendCard from '@/components/TrafficTrendCard.vue'
import { regionCode } from '@/utils/avatar'
import {
  formatBytes,
  formatDate,
  formatDateTime,
  formatDuration,
  formatPercent,
} from '@/utils/format'

defineProps<{
  server: ServerDetail
  serverId: number | null
  load: (params: TrafficQueryParams) => Promise<TrafficSeries>
}>()

defineEmits<{
  (e: 'edit-billing'): void
  (e: 'updated', server: ServerDetail): void
}>()

const billingCycleMap: Record<string, string> = {
  monthly: '月付',
  quarterly: '季付',
  semiannual: '半年付',
  yearly: '年付',
  one_time: '一次性',
}

function priceLabel(s: ServerDetail): string {
  if (s.price_cents === 0) return '未设置'
  try {
    return new Intl.NumberFormat('en-US', {
      style: 'currency',
      currency: s.price_currency,
    }).format(s.price_cents / 100)
  } catch {
    return `${s.price_currency} ${(s.price_cents / 100).toFixed(2)}`
  }
}

function daysUntilExpiry(iso: string | null): number | null {
  if (!iso) return null
  const ms = new Date(iso).getTime()
  if (Number.isNaN(ms)) return null
  return Math.ceil((ms - Date.now()) / 86_400_000)
}

function trafficPercent(s: ServerDetail): number {
  if (s.traffic_limit_bytes <= 0) return 0
  return Math.min(100, (s.monthly_used_bytes / s.traffic_limit_bytes) * 100)
}
</script>

<template>
  <div class="overview-grid">
    <div class="overview-col">
      <section class="card">
        <div class="card-head section-hd">
          <div class="title-inline">
            <h2 class="card-title">
              资源
            </h2>
            <span class="card-sub">Agent 心跳上报 · r{{ server.revision }}</span>
          </div>
          <span class="online-stat">在线用户 <strong class="num">{{ server.online_users }}</strong></span>
        </div>

        <div class="res-grid">
          <div class="res-box">
            <span class="res-label">CPU</span>
            <strong class="res-val num">{{ server.status === 'offline' ? '—' : formatPercent(server.cpu_percent) }}</strong>
            <ProgressBar
              :percent="server.status === 'offline' ? 0 : server.cpu_percent"
              compact
            />
          </div>
          <div class="res-box">
            <span class="res-label">内存</span>
            <strong class="res-val num">{{ server.status === 'offline' ? '—' : formatPercent(server.memory_percent) }}</strong>
            <ProgressBar
              :percent="server.status === 'offline' ? 0 : server.memory_percent"
              compact
            />
          </div>
          <div class="res-box">
            <span class="res-label">磁盘</span>
            <strong class="res-val num">{{ formatPercent(server.disk_percent) }}</strong>
            <ProgressBar
              :percent="server.disk_percent"
              compact
            />
          </div>
          <div class="res-box">
            <span class="res-label">运行时间</span>
            <strong class="res-val res-val-text">{{ server.uptime_seconds ? formatDuration(server.uptime_seconds) : '—' }}</strong>
            <span class="res-foot mono">{{ server.agent ? `Agent v${server.agent.version || '—'}` : 'Agent 未连接' }}</span>
          </div>
        </div>
      </section>

      <TrafficTrendCard
        :key="server.id"
        title="流量趋势"
        subtitle="该服务器节点合计"
        :load="load"
      />
    </div>

    <div class="overview-col">
      <section class="card">
        <div class="card-head section-hd">
          <h2 class="card-title">
            账单与流量
          </h2>
          <button
            type="button"
            class="btn ghost small"
            @click="$emit('edit-billing')"
          >
            <CalendarClock :size="13" />
            编辑
          </button>
        </div>

        <div class="bw-block">
          <div class="bw-row">
            <span>本月已用 · {{ server.traffic_accounting === 'max' ? '取最大计费' : '双向计费' }}</span>
            <strong class="num">{{ server.traffic_limit_bytes > 0 ? `${Math.round(trafficPercent(server))}%` : '不限额' }}</strong>
          </div>
          <ProgressBar :percent="trafficPercent(server)" />
          <div class="bw-row bw-nums mono">
            <span>
              {{ formatBytes(server.monthly_used_bytes) }}
              <span
                v-if="server.monthly_used_bytes > 0"
                class="bw-ud"
              >(↑{{ formatBytes(server.monthly_upload_bytes) }} / ↓{{ formatBytes(server.monthly_download_bytes) }})</span>
            </span>
            <span>{{ server.traffic_limit_bytes > 0 ? formatBytes(server.traffic_limit_bytes) : '不限' }}</span>
          </div>
        </div>

        <dl class="kv-compact">
          <dt>价格</dt>
          <dd class="num">
            <span :class="{ 'text-faint': server.price_cents <= 0 }">{{ priceLabel(server) }}</span>
            <span
              v-if="server.price_cents > 0"
              class="kv-suffix"
            >/ {{ billingCycleMap[server.billing_cycle] || server.billing_cycle }}</span>
          </dd>
          <dt>到期</dt>
          <dd class="mono">
            <span :class="{ 'text-faint': !server.expires_at }">{{ server.expires_at ? formatDate(server.expires_at) : '未设置' }}</span>
            <span
              v-if="daysUntilExpiry(server.expires_at) !== null"
              class="exp-pill"
              :class="{
                danger: (daysUntilExpiry(server.expires_at) ?? 0) <= 0,
                warn: (daysUntilExpiry(server.expires_at) ?? 99) > 0 && (daysUntilExpiry(server.expires_at) ?? 99) <= 10,
              }"
            >
              {{ (daysUntilExpiry(server.expires_at) ?? 0) <= 0 ? '已到期' : `${daysUntilExpiry(server.expires_at)} 天` }}
            </span>
          </dd>
          <dt>流量重置</dt>
          <dd>每月 {{ server.traffic_reset_day || 1 }} 日</dd>
          <dt>离线通知</dt>
          <dd>
            <StatusBadge
              variant="tag"
              :label="server.offline_notify ? '开启' : '关闭'"
              :tone="server.offline_notify ? 'success' : 'muted'"
            />
          </dd>
          <dt>公开可见</dt>
          <dd>
            <StatusBadge
              variant="tag"
              :label="server.public_visible ? '公开' : '隐藏'"
              :tone="server.public_visible ? 'primary' : 'muted'"
            />
          </dd>
        </dl>
      </section>

      <ServerHy2Status
        v-if="server.hy2_rules?.length || server.hy2_status?.rules?.length || server.hy2_status?.error"
        :backend="server.hy2_backend"
        :expected-rules="server.hy2_rules ?? []"
        :status="server.hy2_status"
        :agent-connected="server.status === 'active' && Boolean(server.agent?.last_seen_at)"
      />

      <section class="card">
        <div class="card-head section-hd">
          <h2 class="card-title">
            网络与标识
          </h2>
          <div class="card-head-actions">
            <span
              v-if="server.region"
              class="flag-badge"
            >{{ regionCode(server.region, server.name) }}</span>
            <!-- Keyed per server so a switch remounts it and cancels the
              wait; the old server stays displayed until the new detail
              loads, hence the id guard. -->
            <ServerPublicIPRefreshButton
              v-if="server.id === serverId"
              :key="server.id"
              :server-id="server.id"
              :synced-at="server.public_ip_refreshed_at"
              @updated="$emit('updated', $event)"
            />
          </div>
        </div>

        <dl class="kv-compact">
          <dt>IPv4</dt>
          <dd>
            <CopyText
              v-if="server.ip"
              class="mono"
              :text="server.ip"
            />
            <span
              v-else
              class="text-faint"
            >—</span>
          </dd>
          <dt>IPv6</dt>
          <dd>
            <CopyText
              v-if="server.ipv6"
              class="mono"
              :text="server.ipv6"
            />
            <span
              v-else
              class="text-faint"
            >—</span>
          </dd>
          <dt>观测 IPv4</dt>
          <dd>
            <CopyText
              v-if="server.observed_ip"
              class="mono text-secondary"
              :text="server.observed_ip"
            />
            <span
              v-else
              class="text-faint"
            >—</span>
          </dd>
          <template v-if="server.observed_ipv6">
            <dt>观测 IPv6</dt>
            <dd>
              <CopyText
                class="mono text-secondary"
                :text="server.observed_ipv6"
              />
            </dd>
          </template>
          <dt>地区</dt>
          <dd :class="{ 'text-faint': !server.region }">
            {{ server.region || '—' }}
          </dd>
          <dt>创建时间</dt>
          <dd class="mono text-secondary">
            {{ formatDateTime(server.created_at) }}
          </dd>
        </dl>

        <div
          v-if="server.notes"
          class="notes-box"
        >
          <span class="notes-label">备注</span>
          <p class="notes-text">
            {{ server.notes }}
          </p>
        </div>
      </section>
    </div>
  </div>
</template>

<style scoped>
.section-hd {
  margin-bottom: 14px;
}

.title-inline {
  display: flex;
  align-items: baseline;
  gap: 10px;
  min-width: 0;
  flex-wrap: wrap;
}

.online-stat {
  font-size: 12px;
  color: var(--color-text-secondary);
  white-space: nowrap;
}

.online-stat strong {
  color: var(--color-text);
  font-weight: 600;
}

.overview-grid {
  display: grid;
  grid-template-columns: minmax(0, 2fr) minmax(300px, 1fr);
  gap: 16px;
  align-items: start;
}

.overview-col {
  display: flex;
  flex-direction: column;
  gap: 16px;
  min-width: 0;
}

.overview-col > .card + .card {
  margin-top: 0;
}

.res-grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 18px;
}

.res-box {
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-width: 0;
}

.res-label {
  font-size: 12px;
  color: var(--color-text-secondary);
}

.res-val {
  font-size: 22px;
  font-weight: 600;
  letter-spacing: -0.03em;
  line-height: 1.15;
  margin-bottom: 2px;
}

.res-val-text {
  font-family: var(--font-family);
  font-variant-numeric: tabular-nums;
  font-size: 20px;
  letter-spacing: -0.02em;
}

.res-foot {
  font-size: 11.5px;
  color: var(--color-text-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* Billing & monthly bandwidth block */
.bw-block {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin-bottom: 16px;
}

.bw-row {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 8px;
  font-size: 11.5px;
  color: var(--color-text-secondary);
}

.bw-row strong {
  color: var(--color-text);
  font-weight: 600;
}

.bw-nums {
  font-size: 11.5px;
}

.bw-ud {
  color: var(--color-text-faint);
  font-size: 11px;
  margin-left: 3px;
}

.kv-suffix {
  font-weight: 450;
  font-size: 12px;
  color: var(--color-text-secondary);
}

.exp-pill {
  padding: 1px 6px;
  border-radius: 5px;
  background: var(--color-sunken);
  color: var(--color-text-secondary);
  font-size: 11px;
  font-weight: 560;
}

.exp-pill.warn {
  background: var(--color-warning-soft);
  color: var(--color-warning);
}

.exp-pill.danger {
  background: var(--color-danger-soft);
  color: var(--color-danger);
}

.notes-box {
  margin-top: 12px;
  padding: 10px 12px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-surface-muted);
}

.notes-label {
  display: block;
  margin-bottom: 4px;
  font-size: 11px;
  font-weight: 600;
  color: var(--color-text-secondary);
}

.notes-text {
  margin: 0;
  font-size: 12.5px;
  line-height: 1.55;
  color: var(--color-text);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

@media (max-width: 1024px) {
  .overview-grid {
    grid-template-columns: minmax(0, 1fr);
  }
}

@media (max-width: 640px) {
  .res-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
</style>
