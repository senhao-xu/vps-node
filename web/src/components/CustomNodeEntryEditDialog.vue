<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'
import { RotateCcw } from 'lucide-vue-next'
import { resetCustomNodeEntry, updateCustomNodeEntry } from '@/api/customNodes'
import { errorMessage } from '@/api/http'
import type { CustomNodeEntry } from '@/api/types'
import ErrorBanner from '@/components/ErrorBanner.vue'
import ModalDialog from '@/components/ModalDialog.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'

const props = withDefaults(
  defineProps<{
    open: boolean
    customNodeId?: number | null
    entry?: CustomNodeEntry | null
  }>(),
  { customNodeId: null, entry: null },
)

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'saved', entry: CustomNodeEntry): void
}>()

const name = ref('')
const server = ref('')
const submitting = ref(false)
const resetting = ref(false)
const error = ref('')
const formId = useId()

const busy = computed(() => submitting.value || resetting.value)

watch(
  () => [props.open, props.entry?.key] as const,
  ([open]) => {
    if (!open || !props.entry) return
    error.value = ''
    name.value = props.entry.name
    server.value = props.entry.server
  },
)

function hasControlChars(value: string): boolean {
  for (const ch of value) {
    const code = ch.codePointAt(0) ?? 0
    if (code < 0x20 || code === 0x7f) return true
  }
  return false
}

const validationMessage = computed(() => {
  const trimmedName = name.value.trim()
  if (trimmedName.length > 128) return '名称最长 128 个字符'
  if (hasControlChars(trimmedName)) return '名称不能包含控制字符'

  const trimmedServer = server.value.trim()
  if (trimmedServer.length > 255) return '服务器地址最长 255 个字符'
  if (trimmedServer) {
    if (/[\s/?#@\\]/.test(trimmedServer) || hasControlChars(trimmedServer)) {
      return '服务器地址不能包含协议、路径或空白字符'
    }
  }
  return ''
})

async function submit() {
  if (!props.customNodeId || !props.entry || busy.value) return
  const problem = validationMessage.value
  if (problem) {
    error.value = problem
    return
  }
  submitting.value = true
  error.value = ''
  try {
    const updated = await updateCustomNodeEntry(props.customNodeId, props.entry.key, {
      name: name.value.trim(),
      server: server.value.trim(),
    })
    emit('saved', updated)
    emit('close')
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    submitting.value = false
  }
}

async function resetOverride() {
  if (!props.customNodeId || !props.entry || busy.value) return
  resetting.value = true
  error.value = ''
  try {
    await resetCustomNodeEntry(props.customNodeId, props.entry.key)
    emit('saved', {
      ...props.entry,
      name: props.entry.original_name,
      server: props.entry.original_server,
      has_override: false,
    })
    emit('close')
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    resetting.value = false
  }
}
</script>

<template>
  <ModalDialog
    :open="props.open"
    title="编辑线路名称与 IP"
    :subtitle="props.entry ? `${props.entry.type} · 端口 ${props.entry.port}` : undefined"
    :width="460"
    @close="emit('close')"
  >
    <ErrorBanner
      :message="error"
      @dismiss="error = ''"
    />

    <form
      v-if="props.entry"
      :id="formId"
      class="form"
      @submit.prevent="submit"
    >
      <div class="field">
        <label for="custom-entry-name">显示名称</label>
        <input
          id="custom-entry-name"
          v-model="name"
          type="text"
          maxlength="128"
          :placeholder="props.entry.original_name"
          :disabled="busy"
        >
        <p class="field-hint">
          原始名称：<span class="mono">{{ props.entry.original_name }}</span>（留空或填回原值即恢复默认）
        </p>
      </div>

      <div class="field">
        <label for="custom-entry-server">IP / 服务器地址</label>
        <input
          id="custom-entry-server"
          v-model="server"
          type="text"
          class="mono"
          maxlength="255"
          :placeholder="props.entry.original_server"
          :disabled="busy"
        >
        <p class="field-hint">
          原始地址：<span class="mono">{{ props.entry.original_server }}</span>。支持 IPv4、IPv6 或域名，不包含端口；仅替换连接地址，保留原 TLS/SNI。
        </p>
      </div>
    </form>

    <template #footer>
      <button
        v-if="props.entry?.has_override"
        type="button"
        class="btn ghost reset-btn"
        :class="{ 'is-loading': resetting }"
        :disabled="busy"
        @click="resetOverride"
      >
        <LoadingSpinner
          v-if="resetting"
          size="sm"
        />
        <RotateCcw
          v-else
          :size="14"
        />
        恢复默认
      </button>
      <button
        type="button"
        class="btn secondary"
        :disabled="busy"
        @click="emit('close')"
      >
        取消
      </button>
      <button
        type="submit"
        :form="formId"
        class="btn"
        :class="{ 'is-loading': submitting }"
        :disabled="busy"
      >
        <LoadingSpinner
          v-if="submitting"
          size="sm"
        />
        保存
      </button>
    </template>
  </ModalDialog>
</template>

<style scoped>
.form {
  display: flex;
  flex-direction: column;
  gap: var(--spacing-md);
}

.field-hint {
  margin: 0;
  color: var(--color-text-secondary);
  font-size: var(--font-size-xs);
  line-height: 1.5;
  overflow-wrap: anywhere;
}

.reset-btn {
  margin-right: auto;
}
</style>
