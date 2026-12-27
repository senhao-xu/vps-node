<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { Pencil, Plus, RefreshCw, ShieldCheck, Trash2 } from 'lucide-vue-next'
import {
  applyCertificate,
  createCertificate,
  deleteCertificate,
  listCertificates,
  updateCertificate,
} from '@/api/certificates'
import { errorMessage } from '@/api/http'
import type { TLSCertificate } from '@/api/types'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import ModalDialog from '@/components/ModalDialog.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import ToggleSwitch from '@/components/ui/ToggleSwitch.vue'
import { useToastStore } from '@/stores/toast'
import { formatDate } from '@/utils/format'

const toast = useToastStore()

const items = ref<TLSCertificate[]>([])
const loading = ref(false)
const error = ref('')

const showForm = ref(false)
const editTarget = ref<TLSCertificate | null>(null)
const formName = ref('')
const formCert = ref('')
const formKey = ref('')
const formSyncNodes = ref(true)
const saving = ref(false)
const formError = ref('')

const syncingId = ref<number | null>(null)
const deleteTarget = ref<TLSCertificate | null>(null)
const deleting = ref(false)

function expiryBadge(cert: TLSCertificate): { label: string; tone: 'success' | 'warning' | 'danger' } {
  const ms = new Date(cert.not_after).getTime()
  const days = Math.ceil((ms - Date.now()) / 86_400_000)
  if (days <= 0) return { label: '已过期', tone: 'danger' }
  if (days <= 14) return { label: `剩 ${days} 天`, tone: 'warning' }
  return { label: `剩 ${days} 天`, tone: 'success' }
}

async function load() {
  loading.value = true
  error.value = ''
  try {
    items.value = (await listCertificates()).items
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    loading.value = false
  }
}

function openCreate() {
  editTarget.value = null
  formName.value = ''
  formCert.value = ''
  formKey.value = ''
  formSyncNodes.value = true
  formError.value = ''
  showForm.value = true
}

function openEdit(cert: TLSCertificate) {
  editTarget.value = cert
  formName.value = cert.name
  formCert.value = ''
  formKey.value = ''
  formSyncNodes.value = true
  formError.value = ''
  showForm.value = true
}

async function submitForm() {
  if (saving.value) return
  const name = formName.value.trim()
  const cert = formCert.value.trim()
  const key = formKey.value.trim()
  if (!name) {
    formError.value = '请填写证书名称'
    return
  }
  if (!editTarget.value && (!cert || !key)) {
    formError.value = '请同时粘贴 PEM 证书链与私钥'
    return
  }
  if (editTarget.value && Boolean(cert) !== Boolean(key)) {
    formError.value = '替换证书时必须同时提供 PEM 证书链与私钥'
    return
  }
  saving.value = true
  formError.value = ''
  try {
    if (editTarget.value) {
      const res = await updateCertificate(editTarget.value.id, {
        name,
        certificate: cert || undefined,
        private_key: key || undefined,
        sync_nodes: Boolean(cert) && formSyncNodes.value,
      })
      showForm.value = false
      if (cert && formSyncNodes.value) {
        const failMsg = res.failed_nodes.length > 0 ? `，${res.failed_nodes.length} 个节点失败` : ''
        toast.show(`证书已更新，已同步 ${res.synced_nodes} 个关联节点${failMsg}`, res.failed_nodes.length > 0 ? 'default' : 'success')
      } else {
        toast.show('证书已更新', 'success')
      }
    } else {
      await createCertificate({ name, certificate: cert, private_key: key })
      showForm.value = false
      toast.show('证书已添加', 'success')
    }
    await load()
  } catch (err) {
    formError.value = errorMessage(err)
  } finally {
    saving.value = false
  }
}

async function syncBoundNodes(cert: TLSCertificate) {
  if (syncingId.value !== null) return
  syncingId.value = cert.id
  error.value = ''
  try {
    const res = await applyCertificate(cert.id)
    if (res.failed.length > 0) {
      toast.show(`已同步 ${res.applied} 个节点，${res.failed.length} 个节点失败`, 'default')
      error.value = res.failed.map((f) => `${f.node_name}: ${f.error}`).join('；')
    } else {
      toast.show(`已将证书同步到 ${res.applied} 个关联节点`, 'success')
    }
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    syncingId.value = null
  }
}

async function confirmDelete() {
  const target = deleteTarget.value
  if (!target || deleting.value) return
  deleting.value = true
  error.value = ''
  try {
    await deleteCertificate(target.id)
    deleteTarget.value = null
    toast.show('证书已删除（已关联节点的现有证书副本保持不变）')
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
  <div class="cert-section">
    <div class="sec-head-row">
      <div>
        <h2 class="sec-title">
          TLS 证书库
        </h2>
        <p class="sec-desc">
          集中托管 PEM 证书链与私钥；创建或编辑 TLS 节点时可直接引用，续期后一键推送到全部关联节点
        </p>
      </div>
      <button
        type="button"
        class="btn small"
        @click="openCreate"
      >
        <Plus :size="14" />
        添加证书
      </button>
    </div>

    <ErrorBanner
      :message="error"
      @dismiss="error = ''"
    />

    <div
      v-if="loading"
      class="cert-loading"
    >
      <LoadingSpinner />
    </div>

    <div
      v-else-if="items.length === 0"
      class="cert-empty"
    >
      <ShieldCheck :size="22" />
      <p>尚未添加任何 TLS 证书</p>
      <span class="text-secondary">添加证书后，可在 Hysteria2、AnyTLS、Trojan、VLESS/VMess/HTTP TLS 节点中复用并一键续期推送</span>
    </div>

    <div
      v-else
      class="cert-list"
    >
      <div
        v-for="cert in items"
        :key="cert.id"
        class="cert-card"
      >
        <div class="cert-main">
          <div class="cert-head">
            <strong class="cert-name">{{ cert.name }}</strong>
            <StatusBadge v-bind="expiryBadge(cert)" />
            <span class="chip num">关联 {{ cert.node_count }} 个节点</span>
          </div>
          <div class="cert-domains">
            <span
              v-for="domain in cert.domains"
              :key="domain"
              class="mono domain-pill"
            >{{ domain }}</span>
            <span
              v-if="cert.domains.length === 0"
              class="text-secondary"
            >无域名 SAN</span>
          </div>
          <div class="cert-meta text-secondary">
            <span>签发方：{{ cert.issuer || '未知' }}</span>
            <span>有效期：{{ formatDate(cert.not_before) }} 至 {{ formatDate(cert.not_after) }}</span>
          </div>
        </div>
        <div class="cert-actions">
          <button
            v-if="cert.node_count > 0"
            type="button"
            class="btn secondary small"
            :disabled="syncingId === cert.id"
            title="将此证书立即推送到所有关联节点"
            @click="syncBoundNodes(cert)"
          >
            <RefreshCw :size="13" />
            {{ syncingId === cert.id ? '同步中…' : '同步节点' }}
          </button>
          <button
            type="button"
            class="btn secondary small"
            @click="openEdit(cert)"
          >
            <Pencil :size="13" />
            更新
          </button>
          <button
            type="button"
            class="btn ghost small danger-text"
            @click="deleteTarget = cert"
          >
            <Trash2 :size="13" />
          </button>
        </div>
      </div>
    </div>

    <ModalDialog
      :open="showForm"
      :title="editTarget ? '更新 TLS 证书' : '添加 TLS 证书'"
      :subtitle="editTarget ? '可修改名称，或粘贴新证书链与私钥完成续期' : '证书和私钥将由 Panel 加密保存，不回显明文'"
      :width="560"
      @close="!saving && (showForm = false)"
    >
      <ErrorBanner
        :message="formError"
        @dismiss="formError = ''"
      />
      <div class="cert-form">
        <div class="field">
          <label for="cert-name">证书名称</label>
          <input
            id="cert-name"
            v-model="formName"
            type="text"
            maxlength="64"
            placeholder="例如：*.example.com"
          >
        </div>
        <div class="field">
          <label for="cert-pem">PEM 证书链{{ editTarget ? '（留空保持不变）' : '' }}</label>
          <textarea
            id="cert-pem"
            v-model="formCert"
            class="mono"
            rows="6"
            spellcheck="false"
            :placeholder="editTarget ? '留空保持原证书不变' : '-----BEGIN CERTIFICATE-----\n...'"
          />
        </div>
        <div class="field">
          <label for="cert-key">PEM 私钥{{ editTarget ? '（留空保持不变）' : '' }}</label>
          <textarea
            id="cert-key"
            v-model="formKey"
            class="mono"
            rows="5"
            spellcheck="false"
            :placeholder="editTarget ? '留空保持原私钥不变' : '-----BEGIN PRIVATE KEY-----\n...'"
          />
        </div>
        <div
          v-if="editTarget && editTarget.node_count > 0"
          class="toggle-row"
        >
          <div class="toggle-row-text">
            <span class="toggle-row-label">保存时自动同步到关联节点</span>
            <span class="toggle-row-desc">替换 PEM 后立即更新 {{ editTarget.node_count }} 个绑定节点并触发 Agent 下发</span>
          </div>
          <ToggleSwitch
            v-model="formSyncNodes"
            label="保存时自动同步到关联节点"
          />
        </div>
      </div>
      <template #footer>
        <button
          type="button"
          class="btn secondary"
          :disabled="saving"
          @click="showForm = false"
        >
          取消
        </button>
        <button
          type="button"
          class="btn"
          :disabled="saving"
          @click="submitForm"
        >
          {{ saving ? '保存中…' : '保存' }}
        </button>
      </template>
    </ModalDialog>

    <ConfirmDialog
      :open="deleteTarget !== null"
      title="删除 TLS 证书"
      :message="`确定删除证书「${deleteTarget?.name ?? ''}」吗？\n已关联节点仍保留各自的加密证书副本，不会中断现有代理服务，仅解除后续集中同步关联。`"
      danger
      confirm-text="删除"
      :loading="deleting"
      @cancel="deleteTarget = null"
      @confirm="confirmDelete"
    />
  </div>
</template>

<style scoped>
.cert-section {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.sec-head-row {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}

.sec-title {
  margin: 0 0 2px;
  font-size: 15px;
  font-weight: 600;
}

.sec-desc {
  margin: 0;
  font-size: 12.5px;
  color: var(--color-text-secondary);
}

.cert-loading {
  display: flex;
  justify-content: center;
  padding: 24px 0;
}

.cert-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 6px;
  padding: 28px 16px;
  border: 1px dashed var(--color-border);
  border-radius: var(--radius-md);
  color: var(--color-text-secondary);
  text-align: center;
  font-size: 12.5px;
}

.cert-empty p {
  margin: 0;
  color: var(--color-text);
  font-weight: 560;
}

.cert-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.cert-card {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  padding: 12px 14px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-surface-muted);
  flex-wrap: wrap;
}

.cert-main {
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-width: 0;
  flex: 1;
}

.cert-head {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.cert-name {
  font-size: 13.5px;
  font-weight: 600;
}

.cert-domains {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.domain-pill {
  padding: 2px 7px;
  border-radius: var(--radius-sm);
  border: 1px solid var(--color-border);
  background: var(--color-surface);
  font-size: 11.5px;
}

.cert-meta {
  display: flex;
  gap: 14px;
  flex-wrap: wrap;
  font-size: 11.5px;
}

.cert-actions {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex: none;
}

.danger-text {
  color: var(--color-danger);
}

.cert-form {
  display: flex;
  flex-direction: column;
  gap: 12px;
}
</style>
