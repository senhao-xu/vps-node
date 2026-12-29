<script setup lang="ts">
import { computed } from 'vue'
import { Copy, KeyRound, RefreshCw } from 'lucide-vue-next'
import type { ServerDetail } from '@/api/types'
import ErrorBanner from '@/components/ErrorBanner.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import SegmentedControl from '@/components/ui/SegmentedControl.vue'
import { useToastStore } from '@/stores/toast'
import type { InstallTab } from '@/components/server-detail/types'
import type { AgentKeyStatus } from '@/composables/useServerDetailData'
import { useCopyFeedback } from '@/utils/clipboard'
import { formatDateTime, formatRelative } from '@/utils/format'
import { binaryInstallCommand, binaryUninstallCommand, dockerInstallCommand, dockerUninstallCommand } from '@/utils/installCommands'
import { sameAgentCodeDifferentVersion, serverStatusInfo, VERSION_MISMATCH_HINT } from '@/utils/labels'

const props = defineProps<{
  server: ServerDetail
  agentKey: string
  agentKeyError: string
  // Drives which actions are offered. "Generate" appears only for `missing`
  // (the panel said there is no key); while loading, or after a failed /
  // unreadable read, the key may exist and only a confirmed reset may replace it.
  agentKeyStatus: AgentKeyStatus
  generatingAgentKey: boolean
}>()

defineEmits<{
  (e: 'generate'): void
  (e: 'request-reset'): void
  (e: 'retry-load'): void
  (e: 'dismiss-key-error'): void
}>()
const toast = useToastStore()

// Page-owned so the chosen install method survives switching tabs and back.
const installTab = defineModel<InstallTab>('installTab', { required: true })

const installTabItems: Array<{ value: InstallTab; label: string }> = [
  { value: 'docker', label: 'Docker 安装' },
  { value: 'binary', label: '二进制安装' },
]

const panelOrigin = window.location.origin
const installNotes: Record<InstallTab, string> = {
  binary: '一行命令：由面板直接提供安装脚本，在目标 VPS 上下载并校验 Agent 二进制、注册为 systemd 服务并启动；凭据通过环境变量传给安装脚本。更新时重新执行同一命令即可覆盖升级，已有的 /etc/panel-agent/agent.yaml 会保留。',
  docker: '从 ghcr.io 拉取镜像，使用 host 网络并授予 NET_RAW 回程探测和 NET_ADMIN 端口转发权限。旧容器首次接入面板更新时需重建，执行前请保留自定义启动参数。命令会清理旧容器与镜像，并挂载 panel-agent-data 卷保存更新版本。后续可在服务器列表更新 Agent。',
}
const uninstallNotes: Record<InstallTab, string> = {
  binary: '停止并禁用 panel-agent 服务，移除 service 文件、二进制与 /etc/panel-agent 配置目录，彻底移除 Agent。',
  docker: '停止并删除 panel-agent 容器及本地镜像，保留 panel-agent-data 更新卷。重装时将复用卷内已验证的版本。',
}

const { copied: commandCopied, copy: copyCmd } = useCopyFeedback()
const { copied: keyCopied, copy: copyKeyFn } = useCopyFeedback()
const { copied: uninstallCopied, copy: copyUninstallFn } = useCopyFeedback()

const activeInstallCommand = computed(() =>
  installTab.value === 'docker'
    ? dockerInstallCommand(panelOrigin, props.server.id, props.agentKey)
    : binaryInstallCommand(panelOrigin, props.server.id, props.agentKey),
)

const activeUninstallCommand = computed(() =>
  installTab.value === 'docker' ? dockerUninstallCommand() : binaryUninstallCommand(),
)

// 由面板按 Agent 代码摘要判定；版本号不同但代码一致（Agent 镜像未随面板重建）时不算
const agentVersionMismatch = computed(() => props.server.agent_outdated)
const sameCodeOtherBuild = computed(() => sameAgentCodeDifferentVersion(props.server))

// A revealed key is the only state that shows the key itself; everything else
// is keyed off the status, never off "agentKey happens to be empty".
const hasKey = computed(() => props.agentKeyStatus === 'ready' && props.agentKey !== '')
const keyPending = computed(() => props.agentKeyStatus === 'idle' || props.agentKeyStatus === 'loading')

async function copyInstallCommand() {
  await copyCmd(activeInstallCommand.value)
  toast.show('安装命令已复制')
}

async function copyUninstallCommand() {
  await copyUninstallFn(activeUninstallCommand.value)
  toast.show('卸载命令已复制')
}

async function copyAgentKey() {
  await copyKeyFn(props.agentKey)
  toast.show('Agent Key 已复制')
}
</script>

<template>
  <div class="agent-grid">
    <section class="card">
      <div class="card-head section-hd">
        <h2 class="card-title">
          Agent 状态
        </h2>
        <StatusBadge v-bind="serverStatusInfo(server.status)" />
      </div>
      <dl
        v-if="server.agent"
        class="kv-compact"
      >
        <dt>Agent ID</dt>
        <dd class="mono">
          #{{ server.agent.id }}
        </dd>
        <dt>版本</dt>
        <dd class="mono">
          <span class="ver-inline">
            {{ server.agent.version || '—' }}
            <span
              v-if="agentVersionMismatch"
              class="ver-warn-wrap"
              :title="VERSION_MISMATCH_HINT"
            >
              <StatusBadge
                variant="tag"
                tone="warning"
                label="版本不一致"
              />
            </span>
            <span
              v-else-if="sameCodeOtherBuild"
              class="ver-warn-wrap"
              title="Agent 代码与面板一致，只是构建版本号不同，无需更新"
            >
              <StatusBadge
                variant="tag"
                tone="success"
                label="代码一致"
              />
            </span>
          </span>
        </dd>
        <dt>最后心跳</dt>
        <dd>
          <span>{{ server.agent.last_seen_at ? formatRelative(server.agent.last_seen_at) : '从未' }}</span>
          <small
            v-if="server.agent.last_seen_at"
            class="text-secondary mono"
          >
            ({{ formatDateTime(server.agent.last_seen_at) }})
          </small>
        </dd>
        <dt>配置版本</dt>
        <dd class="mono">
          r{{ server.revision }}
        </dd>
        <dt>连接时间</dt>
        <dd class="mono text-secondary">
          {{ formatDateTime(server.agent.connected_at) }}
        </dd>
      </dl>
      <div
        v-else
        class="agent-empty-note"
      >
        该服务器尚未有 Agent 接入。请生成 Agent Key 后在目标 VPS 上运行右侧的安装命令。
      </div>
    </section>

    <section class="card">
      <div class="card-head section-hd">
        <h2 class="card-title">
          安装与凭证
        </h2>
        <SegmentedControl
          v-model="installTab"
          :items="installTabItems"
          aria-label="安装方式"
        />
      </div>

      <ErrorBanner
        v-if="agentKeyError"
        :message="agentKeyError"
        @dismiss="$emit('dismiss-key-error')"
      />

      <div class="key-banner">
        <KeyRound
          :size="16"
          class="key-ic"
        />
        <div class="key-copy">
          <strong>Agent Key</strong>
          <span
            v-if="hasKey"
            class="mono key-val"
          >{{ agentKey }}</span>
          <span v-else-if="keyPending">正在读取 Agent Key…</span>
          <span v-else-if="agentKeyStatus === 'missing'">尚未生成；生成后请在目标 VPS 上运行安装命令</span>
          <span v-else>暂时无法读取，不能确定是否已生成；请重试</span>
        </div>
        <div class="key-acts">
          <template v-if="hasKey">
            <button
              type="button"
              class="btn secondary small"
              @click="copyAgentKey"
            >
              <Copy :size="13" />
              {{ keyCopied ? '已复制' : '复制' }}
            </button>
            <button
              type="button"
              class="btn secondary small"
              :disabled="generatingAgentKey"
              @click="$emit('request-reset')"
            >
              <RefreshCw :size="13" />
              重置
            </button>
          </template>
          <button
            v-else-if="agentKeyStatus === 'missing'"
            type="button"
            class="btn small"
            :disabled="generatingAgentKey"
            @click="$emit('generate')"
          >
            {{ generatingAgentKey ? '生成中…' : '生成 Key' }}
          </button>
          <template v-else-if="agentKeyStatus === 'error'">
            <button
              type="button"
              class="btn secondary small"
              :disabled="generatingAgentKey"
              @click="$emit('retry-load')"
            >
              重试读取
            </button>
            <button
              type="button"
              class="btn secondary small"
              :disabled="generatingAgentKey"
              @click="$emit('request-reset')"
            >
              <RefreshCw :size="13" />
              重置
            </button>
          </template>
          <button
            v-else
            type="button"
            class="btn small"
            disabled
          >
            读取中…
          </button>
        </div>
      </div>

      <div class="code-box">
        <button
          type="button"
          class="btn secondary small code-copy-btn"
          @click="copyInstallCommand"
        >
          <Copy :size="12" />
          {{ commandCopied ? '已复制' : '复制命令' }}
        </button>
        <pre class="mono">{{ activeInstallCommand }}</pre>
      </div>
      <p class="form-help install-note">
        {{ installNotes[installTab] }}
      </p>
      <p class="form-help install-note">
        安装命令默认包含 HY2 端口跳跃所需的 NET_ADMIN 权限。旧版本 Agent 升级后需重新执行本页安装命令，否则无法自动配置端口转发。
      </p>

      <div class="uninstall-block">
        <h3 class="uninstall-title">
          卸载 / 清理
        </h3>
        <div class="code-box">
          <button
            type="button"
            class="btn secondary small code-copy-btn"
            @click="copyUninstallCommand"
          >
            <Copy :size="12" />
            {{ uninstallCopied ? '已复制' : '复制命令' }}
          </button>
          <pre class="mono">{{ activeUninstallCommand }}</pre>
        </div>
        <p class="form-help install-note">
          {{ uninstallNotes[installTab] }}
        </p>
      </div>
    </section>
  </div>
</template>

<style scoped>
.section-hd {
  margin-bottom: 14px;
}

.agent-empty-note {
  padding: 12px 14px;
  border: 1px dashed var(--color-border-strong);
  border-radius: var(--radius-md);
  background: var(--color-surface-muted);
  color: var(--color-text-secondary);
  font-size: 12.5px;
  line-height: 1.6;
}

/* Agent tab */
.ver-inline {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.ver-warn-wrap {
  display: inline-flex;
  cursor: help;
}

.agent-grid {
  display: grid;
  grid-template-columns: minmax(280px, 1fr) minmax(0, 1.6fr);
  gap: 16px;
  align-items: start;
}

.agent-grid > .card + .card {
  margin-top: 0;
}

.key-banner {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
  padding: 11px 14px;
  border: 1px dashed var(--color-border-strong);
  border-radius: var(--radius-md);
  background: var(--color-surface-muted);
  margin-bottom: 12px;
}

.key-ic {
  flex: none;
  color: var(--color-text-secondary);
}

.key-copy {
  flex: 1;
  min-width: 160px;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.key-copy strong {
  font-size: 12.5px;
}

.key-copy span {
  font-size: 12px;
  color: var(--color-text-secondary);
  word-break: break-all;
}

.key-val {
  color: var(--color-accent) !important;
}

.key-acts {
  display: inline-flex;
  gap: 6px;
}

.code-box {
  position: relative;
  border: 1px solid var(--color-code-border);
  border-radius: var(--radius-md);
  background: var(--color-code-bg);
  padding: 12px 14px;
}

.code-box pre {
  margin: 0;
  padding-right: 92px;
  font-size: 12px;
  line-height: 1.6;
  white-space: pre-wrap;
  word-break: break-all;
  color: var(--color-text-ink-2);
}

.code-copy-btn {
  position: absolute;
  top: 8px;
  right: 8px;
}

.install-note {
  margin-top: 10px;
}

.uninstall-block {
  margin-top: 16px;
  padding-top: 14px;
  border-top: 1px solid var(--color-border);
}

.uninstall-title {
  margin: 0 0 10px;
  font-size: 13px;
  font-weight: 600;
  color: var(--color-text-secondary);
}

@media (max-width: 1024px) {
  .agent-grid {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
