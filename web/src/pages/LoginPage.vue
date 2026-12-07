<script setup lang="ts">
import { ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Monitor, Moon, Sun } from 'lucide-vue-next'
import { useAuthStore } from '@/stores/auth'
import { useThemeStore, type ThemeMode } from '@/stores/theme'
import { errorMessage } from '@/api/http'
import ErrorBanner from '@/components/ErrorBanner.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import type { LucideIcon } from 'lucide-vue-next'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const theme = useThemeStore()

const username = ref('')
const password = ref('')
const submitting = ref(false)
const error = ref('')

const themeOptions: Array<{ mode: ThemeMode; label: string; icon: LucideIcon }> = [
  { mode: 'light', label: '浅色', icon: Sun },
  { mode: 'dark', label: '深色', icon: Moon },
  { mode: 'system', label: '跟随系统', icon: Monitor },
]

async function submit() {
  if (!username.value.trim() || !password.value) {
    error.value = '请输入用户名和密码'
    return
  }
  submitting.value = true
  error.value = ''
  try {
    await auth.login(username.value.trim(), password.value)
    const redirect = route.query.redirect
    const target = typeof redirect === 'string' && redirect.startsWith('/') ? redirect : '/'
    await router.replace(target)
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <section class="login-page">
    <div
      class="theme-switch"
      role="group"
      aria-label="主题"
    >
      <button
        v-for="option in themeOptions"
        :key="option.mode"
        type="button"
        class="theme-option"
        :class="{ active: theme.mode === option.mode }"
        :title="option.label"
        :aria-label="option.label"
        :aria-pressed="theme.mode === option.mode"
        @click="theme.setMode(option.mode)"
      >
        <component
          :is="option.icon"
          :size="15"
        />
      </button>
    </div>
    <div class="login-wrap">
      <div class="login-heading">
        <span class="brand-mark">VN</span>
        <h1 class="login-title">
          VPS Node
        </h1>
        <p class="login-sub text-secondary">
          管理面板
        </p>
      </div>
      <form
        class="card login-form"
        @submit.prevent="submit"
      >
        <h2 class="login-card-title">
          登录
        </h2>
        <p class="login-card-desc text-secondary">
          请使用管理员账号登录
        </p>
        <ErrorBanner
          :message="error"
          @dismiss="error = ''"
        />
        <div class="field">
          <label for="login-username">用户名</label>
          <input
            id="login-username"
            v-model="username"
            type="text"
            autocomplete="username"
            placeholder="用户名"
          >
        </div>
        <div class="field">
          <label for="login-password">密码</label>
          <input
            id="login-password"
            v-model="password"
            type="password"
            autocomplete="current-password"
            placeholder="密码"
          >
        </div>
        <button
          type="submit"
          class="btn"
          :class="{ 'is-loading': submitting }"
          :disabled="submitting"
        >
          <LoadingSpinner
            v-if="submitting"
            size="sm"
          />
          {{ submitting ? '登录中…' : '登录' }}
        </button>
      </form>
    </div>
  </section>
</template>

<style scoped>
.login-page {
  position: relative;
  display: flex;
  min-height: 100vh;
  align-items: center;
  justify-content: center;
  padding: var(--spacing-lg);
  background-color: var(--color-bg);
  background-image:
    var(--color-surface-glow),
    radial-gradient(var(--color-grid-dot) 1px, transparent 1px);
  background-size: 100% 100%, 24px 24px;
}

.theme-switch {
  position: absolute;
  top: var(--spacing-md);
  right: var(--spacing-md);
}

.login-wrap {
  display: flex;
  width: min(408px, 100%);
  flex-direction: column;
  gap: 20px;
}

.login-heading {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 11px;
}

.brand-mark {
  display: grid;
  width: 38px;
  height: 38px;
  place-items: center;
  border-radius: var(--radius-md);
  background: var(--color-shell-badge-bg);
  color: var(--color-shell-badge-fg);
  font-size: 13px;
  font-weight: 850;
  letter-spacing: 0.02em;
  box-shadow: var(--shadow-hover);
}

.login-title {
  margin: 0;
  font-size: var(--font-size-xl);
  font-weight: 800;
  letter-spacing: -0.02em;
}

.login-sub {
  margin: 0;
  padding-left: 11px;
  border-left: 1px solid var(--color-border-strong);
  font-size: var(--font-size-sm);
  font-weight: 500;
}

.login-form {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 16px;
  overflow: hidden;
  padding: 28px 26px 26px;
  box-shadow: var(--shadow-dialog);
}

.login-form::before {
  content: '';
  position: absolute;
  top: 0;
  right: 0;
  left: 0;
  height: 3px;
  background: var(--color-brand-gradient);
}

.login-card-title {
  margin: 0;
  font-size: 19px;
  font-weight: 750;
  letter-spacing: -0.015em;
}

.login-card-desc {
  margin: -10px 0 2px;
  font-size: var(--font-size-sm);
}

.login-form .btn {
  width: 100%;
  margin-top: 4px;
  min-height: 42px;
}

@media (max-width: 480px) {
  .login-page {
    align-items: flex-start;
    padding: 76px 12px 24px;
  }
}
</style>
