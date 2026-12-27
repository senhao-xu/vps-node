<script setup lang="ts">
import { ref } from 'vue'
import { changeAdminPassword } from '@/api/auth'
import { errorMessage } from '@/api/http'
import ErrorBanner from '@/components/ErrorBanner.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import { useAuthStore } from '@/stores/auth'
import { useOverviewStore } from '@/stores/overview'
import { useToastStore } from '@/stores/toast'

const auth = useAuthStore()
const overview = useOverviewStore()
const toast = useToastStore()

const currentPassword = ref('')
const newPassword = ref('')
const confirmPassword = ref('')
const saving = ref(false)
const error = ref('')

function utf8ByteLength(text: string): number {
  return new TextEncoder().encode(text).length
}

function validate(): string {
  if (!currentPassword.value) return '请输入当前密码'
  if (!newPassword.value.trim()) return '请输入有效的新密码，不能全为空白'
  if (Array.from(newPassword.value).length < 8) return '新密码至少需要 8 个字符'
  if (utf8ByteLength(newPassword.value) > 72) return '新密码长度不能超过 72 字节'
  if (newPassword.value === currentPassword.value) return '新密码不能与当前密码相同'
  if (newPassword.value !== confirmPassword.value) return '两次输入的新密码不一致'
  return ''
}

async function submit() {
  if (saving.value) return
  const problem = validate()
  if (problem) {
    error.value = problem
    return
  }
  saving.value = true
  error.value = ''
  try {
    await changeAdminPassword(currentPassword.value, newPassword.value)
    currentPassword.value = ''
    newPassword.value = ''
    confirmPassword.value = ''
    overview.reconnectEvents()
    toast.show('管理员密码已修改，其他登录会话已退出', 'success')
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <form
    class="sec-body"
    @submit.prevent="submit"
  >
    <div>
      <h2 class="sec-title">
        账号安全
      </h2>
      <p class="sec-desc">
        修改当前管理员（<strong class="mono">{{ auth.username || 'admin' }}</strong>）的登录密码。修改后会立即轮换当前会话并退出其他设备上的登录。
      </p>
    </div>

    <ErrorBanner
      :message="error"
      @dismiss="error = ''"
    />

    <div class="field narrow-field">
      <label for="admin-current-password">当前密码</label>
      <input
        id="admin-current-password"
        v-model="currentPassword"
        type="password"
        autocomplete="current-password"
        :disabled="saving"
      >
    </div>

    <div class="row-2">
      <div class="field">
        <label for="admin-new-password">新密码</label>
        <input
          id="admin-new-password"
          v-model="newPassword"
          type="password"
          autocomplete="new-password"
          :disabled="saving"
        >
        <p class="form-help">
          至少 8 个字符且不超过 72 字节，避免常见弱密码
        </p>
      </div>

      <div class="field">
        <label for="admin-confirm-password">确认新密码</label>
        <input
          id="admin-confirm-password"
          v-model="confirmPassword"
          type="password"
          autocomplete="new-password"
          :disabled="saving"
        >
      </div>
    </div>

    <div class="section-foot">
      <button
        type="submit"
        class="btn"
        :class="{ 'is-loading': saving }"
        :disabled="saving"
      >
        <LoadingSpinner
          v-if="saving"
          size="sm"
        />
        {{ saving ? '修改中…' : '修改密码' }}
      </button>
    </div>
  </form>
</template>

<style scoped>
.sec-body {
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.sec-title {
  margin: 0 0 4px;
  font-size: 15px;
  font-weight: 650;
}

.sec-desc {
  margin: 0;
  font-size: 12.5px;
  color: var(--color-text-secondary);
}

.row-2 {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 14px;
}

.narrow-field {
  max-width: 340px;
}

.section-foot {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 4px;
  padding-top: 16px;
  border-top: 1px solid var(--color-border);
}

@media (max-width: 899px) {
  .row-2 {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
