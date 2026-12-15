<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ArrowRight, Monitor, Moon, Sun, type LucideIcon } from 'lucide-vue-next'
import { useAuthStore } from '@/stores/auth'
import { useThemeStore, type ThemeMode } from '@/stores/theme'
import { getSetupStatus } from '@/api/auth'
import { ApiError, errorMessage } from '@/api/http'
import ErrorBanner from '@/components/ErrorBanner.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const theme = useThemeStore()

const username = ref('')
const password = ref('')
const confirmation = ref('')
const mode = ref<'loading' | 'failed' | 'setup' | 'login'>('loading')
const isSetup = computed(() => mode.value === 'setup')
const submitting = ref(false)
const error = ref('')
const appVersion = __APP_VERSION__

const submitLabel = computed(() => {
  if (isSetup.value) return submitting.value ? '创建中…' : '创建并登录'
  return submitting.value ? '登录中…' : '登录'
})

const themeOptions: Array<{ mode: ThemeMode; label: string; icon: LucideIcon }> = [
  { mode: 'light', label: '浅色', icon: Sun },
  { mode: 'dark', label: '深色', icon: Moon },
  { mode: 'system', label: '跟随系统', icon: Monitor },
]

const topoNodes: Array<[number, number]> = [
  [120, 140],
  [300, 90],
  [460, 200],
  [200, 300],
  [380, 360],
  [560, 320],
  [120, 460],
  [320, 520],
  [520, 480],
]

const topoEdges: Array<[number, number]> = [
  [0, 1],
  [1, 2],
  [0, 3],
  [3, 4],
  [2, 5],
  [4, 5],
  [3, 6],
  [6, 7],
  [4, 7],
  [7, 8],
  [5, 8],
  [1, 4],
]

async function checkSetup() {
  mode.value = 'loading'
  error.value = ''
  try {
    const { required } = await getSetupStatus()
    if (!route.meta.public) return
    if (!required && route.name === 'setup' && await auth.hydrate()) {
      await router.replace('/')
      return
    }
    const target = required ? 'setup' : 'login'
    if (route.name !== target) await router.replace({ name: target })
    mode.value = target
  } catch (err) {
    mode.value = 'failed'
    error.value = errorMessage(err)
  }
}

onMounted(checkSetup)

function setupMayHaveCompleted(err: unknown): boolean {
  if (!(err instanceof ApiError)) return true
  return err.status === 409 || err.status === 0 || err.status >= 500 || err.code === 'bad_response'
}

async function submit() {
  if (submitting.value || (mode.value !== 'login' && !isSetup.value)) return
  if (!username.value.trim() || !password.value) {
    error.value = '请输入用户名和密码'
    return
  }
  if (isSetup.value) {
    const encoder = new TextEncoder()
    if (encoder.encode(username.value.trim()).length > 128) {
      error.value = '用户名不能超过 128 字节'
      return
    }
    if (!password.value.trim() || [...password.value].length < 8 || encoder.encode(password.value).length > 72) {
      error.value = '密码至少需要 8 个字符，不能全为空格或超过 72 字节'
      return
    }
    if (password.value !== confirmation.value) {
      error.value = '两次输入的密码不一致'
      return
    }
  }
  submitting.value = true
  error.value = ''
  try {
    if (isSetup.value) {
      await auth.initialize(username.value.trim(), password.value)
      await router.replace('/')
      return
    }
    await auth.login(username.value.trim(), password.value)
    const redirect = route.query.redirect
    const target =
      typeof redirect === 'string' &&
      redirect.startsWith('/') &&
      !redirect.startsWith('//') &&
      !redirect.startsWith('/\\')
        ? redirect
        : '/'
    await router.replace(target)
  } catch (err) {
    if (isSetup.value && setupMayHaveCompleted(err)) {
      password.value = ''
      confirmation.value = ''
      await checkSetup()
      if (mode.value === 'login') error.value = '面板已完成初始化，请使用管理员账号登录'
      if (isSetup.value) error.value = errorMessage(err)
      return
    }
    error.value = errorMessage(err)
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <section class="login-split">
    <aside
      class="login-art"
      aria-hidden="true"
    >
      <svg
        class="topo-svg"
        viewBox="0 0 700 700"
        preserveAspectRatio="xMidYMid slice"
      >
        <line
          v-for="([a, b], idx) in topoEdges"
          :key="`e-${idx}`"
          :x1="topoNodes[a]?.[0]"
          :y1="topoNodes[a]?.[1]"
          :x2="topoNodes[b]?.[0]"
          :y2="topoNodes[b]?.[1]"
          class="topo-line"
        />
        <g
          v-for="([cx, cy], idx) in topoNodes"
          :key="`n-${idx}`"
        >
          <circle
            v-if="idx === 4"
            :cx="cx"
            :cy="cy"
            r="20"
            class="topo-halo"
          />
          <circle
            :cx="cx"
            :cy="cy"
            :r="idx === 4 ? 7 : 4"
            :class="idx === 4 ? 'topo-center' : 'topo-node'"
          />
        </g>
      </svg>

      <div class="art-brand">
        <span class="art-logo" />
        <div>
          <strong>VPS Node</strong>
          <small class="mono">multi-node panel · {{ appVersion }}</small>
        </div>
      </div>

      <div class="art-copy">
        <h2>
          一个面板，<br>掌控所有节点与用户。
        </h2>
        <p>
          Panel 是唯一业务数据源；Agent 内嵌 sing-box，按版本拉取配置、上报流量、在线设备与线路检测。
        </p>
      </div>

      <div class="art-pillars mono">
        <div>
          <strong>Panel</strong>
          <span>唯一数据源</span>
        </div>
        <div>
          <strong>Agent</strong>
          <span>内嵌 sing-box</span>
        </div>
        <div>
          <strong>Probes</strong>
          <span>IP / 解锁 / 回程</span>
        </div>
      </div>
    </aside>

    <div class="login-main">
      <div
        class="theme-switch login-theme"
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
            :size="14"
          />
        </button>
      </div>

      <LoadingSpinner
        v-if="mode === 'loading'"
        label="正在确认面板初始化状态"
      />
      <div
        v-else-if="mode === 'failed'"
        class="login-form"
      >
        <h1 class="login-heading">
          无法获取面板初始化状态
        </h1>
        <ErrorBanner
          :message="error"
          @dismiss="error = ''"
        />
        <button
          type="button"
          class="btn"
          @click="checkSetup"
        >
          重试
        </button>
      </div>
      <form
        v-else
        class="login-form"
        @submit.prevent="submit"
      >
        <div class="mobile-brand">
          <span class="mobile-logo" />
          <strong>VPS Node</strong>
        </div>

        <h1 class="login-heading">
          {{ isSetup ? '创建管理员账号' : '登录控制台' }}
        </h1>
        <p class="login-desc text-secondary">
          {{ isSetup ? '首次使用 VPS Node，设置登录凭据后即可进入控制台。' : '使用管理员账户继续' }}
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
            placeholder="admin"
          >
        </div>

        <div class="field">
          <label for="login-password">密码</label>
          <input
            id="login-password"
            v-model="password"
            type="password"
            :autocomplete="isSetup ? 'new-password' : 'current-password'"
            :placeholder="isSetup ? '至少 8 个字符，请避免常见弱密码' : '••••••••'"
          >
        </div>

        <div
          v-if="isSetup"
          class="field"
        >
          <label for="setup-confirmation">确认密码</label>
          <input
            id="setup-confirmation"
            v-model="confirmation"
            type="password"
            autocomplete="new-password"
            placeholder="再次输入密码"
          >
        </div>

        <button
          type="submit"
          class="btn submit-btn"
          :class="{ 'is-loading': submitting }"
          :disabled="submitting"
        >
          <LoadingSpinner
            v-if="submitting"
            size="sm"
          />
          <span>{{ submitLabel }}</span>
          <ArrowRight
            v-if="!submitting"
            :size="15"
            aria-hidden="true"
          />
        </button>
      </form>
    </div>
  </section>
</template>

<style scoped>
.login-split {
  display: grid;
  grid-template-columns: 1.1fr 1fr;
  min-height: 100vh;
  background: var(--color-bg);
}

.login-art {
  position: relative;
  display: flex;
  flex-direction: column;
  padding: 40px 44px;
  background: var(--color-login-art-bg);
  color: var(--color-login-art-ink);
  overflow: hidden;
}

.login-art > *:not(.topo-svg) {
  position: relative;
  z-index: 1;
}

.topo-svg {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  opacity: 0.9;
}

.topo-line {
  stroke: var(--color-login-art-line);
  stroke-width: 1;
}

.topo-node {
  fill: var(--color-login-art-node);
}

.topo-center {
  fill: var(--color-accent);
}

.topo-halo {
  fill: none;
  stroke: var(--color-accent);
  stroke-opacity: 0.35;
}

.art-brand {
  display: inline-flex;
  align-items: center;
  gap: 10px;
}

.art-logo {
  display: grid;
  width: 28px;
  height: 28px;
  place-items: center;
  border-radius: 8px;
  background: var(--color-login-art-ink);
}

.art-logo::after {
  content: '';
  width: 8px;
  height: 8px;
  border-radius: var(--radius-full);
  background: var(--color-accent);
}

.art-brand strong {
  display: block;
  font-size: 14px;
  letter-spacing: -0.01em;
}

.art-brand small {
  font-size: 11px;
  color: var(--color-login-art-muted);
}

.art-copy {
  margin: auto 0 28px;
}

.art-copy h2 {
  margin: 0 0 12px;
  max-width: 440px;
  font-size: 34px;
  font-weight: 660;
  letter-spacing: -0.03em;
  line-height: 1.18;
}

.art-copy p {
  margin: 0;
  max-width: 420px;
  color: var(--color-login-art-muted);
  font-size: 14px;
  line-height: 1.65;
}

.art-pillars {
  display: flex;
  gap: 32px;
  font-size: 12px;
  color: var(--color-login-art-muted);
}

.art-pillars strong {
  display: block;
  font-size: 16px;
  font-weight: 650;
  color: var(--color-login-art-ink);
  margin-bottom: 2px;
}

.login-main {
  position: relative;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 40px 24px;
}

.login-theme {
  position: absolute;
  top: 20px;
  right: 20px;
}

.login-form {
  display: flex;
  flex-direction: column;
  gap: 16px;
  width: min(350px, 100%);
}

.mobile-brand {
  display: none;
  align-items: center;
  gap: 10px;
  margin-bottom: 6px;
}

.mobile-logo {
  display: grid;
  width: 28px;
  height: 28px;
  place-items: center;
  border-radius: 8px;
  background: var(--color-primary);
}

.mobile-logo::after {
  content: '';
  width: 8px;
  height: 8px;
  border-radius: var(--radius-full);
  background: var(--color-accent);
}

.login-heading {
  margin: 0;
  font-size: 23px;
  font-weight: 660;
  letter-spacing: -0.02em;
}

.login-desc {
  margin: -10px 0 6px;
  font-size: 13.5px;
}

.submit-btn {
  width: 100%;
  min-height: 38px;
  margin-top: 4px;
}

@media (max-width: 899px) {
  .login-split {
    grid-template-columns: 1fr;
  }

  .login-art {
    display: none;
  }

  .mobile-brand {
    display: inline-flex;
  }
}
</style>
