<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { ShieldCheck } from 'lucide-vue-next'
import { listCertificates } from '@/api/certificates'
import type { TLSCertificate } from '@/api/types'
import AppSelect from '@/components/ui/AppSelect.vue'
import { formatDate } from '@/utils/format'

const props = defineProps<{
  modelValue: number | null
  boundCertId?: number | null
}>()

const emit = defineEmits<{
  (e: 'update:modelValue', id: number | null): void
  (e: 'select', payload: { id: number | null; domains: string[] }): void
}>()

const certs = ref<TLSCertificate[]>([])
const loaded = ref(false)

const options = computed(() => [
  { value: '', label: '手动粘贴 PEM（或保持原证书不变）' },
  ...certs.value.map((c) => ({
    value: String(c.id),
    label: `${c.name}（到期 ${formatDate(c.not_after)}）`,
  })),
])

const selectedCert = computed(() =>
  props.modelValue ? certs.value.find((c) => c.id === props.modelValue) ?? null : null,
)

const boundCertName = computed(() =>
  props.boundCertId ? certs.value.find((c) => c.id === props.boundCertId)?.name ?? `#${props.boundCertId}` : '',
)

function onPick(raw: string) {
  const id = raw ? Number(raw) : null
  const cert = id ? certs.value.find((c) => c.id === id) : null
  emit('update:modelValue', id)
  emit('select', { id, domains: cert?.domains ?? [] })
}

onMounted(async () => {
  try {
    certs.value = (await listCertificates()).items
  } catch {
    certs.value = []
  } finally {
    loaded.value = true
  }
})
</script>

<template>
  <div
    v-if="loaded && certs.length > 0"
    class="cert-picker"
  >
    <div class="picker-head">
      <ShieldCheck :size="14" />
      <span>从证书库选用</span>
      <span
        v-if="boundCertName && !selectedCert"
        class="picker-bound"
      >当前已绑定：{{ boundCertName }}</span>
    </div>
    <AppSelect
      :model-value="props.modelValue ? String(props.modelValue) : ''"
      :options="options"
      label="从证书库选择 TLS 证书"
      @update:model-value="onPick"
    />
    <p
      v-if="selectedCert"
      class="picker-hint"
    >
      将注入证书「{{ selectedCert.name }}」（域名：{{ selectedCert.domains.join(', ') || '—' }}），下方 PEM 框无需重复粘贴。
    </p>
  </div>
</template>

<style scoped>
.cert-picker {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 10px 12px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-surface);
}

.picker-head {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  font-weight: 600;
  color: var(--color-text);
}

.picker-bound {
  margin-left: auto;
  font-size: 11.5px;
  font-weight: 500;
  color: var(--color-accent);
}

.picker-hint {
  margin: 0;
  font-size: 11.5px;
  color: var(--color-text-secondary);
}
</style>
