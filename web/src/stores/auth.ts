import { ref } from 'vue'
import { defineStore } from 'pinia'
import { getAdminMe, initializeAdmin, loginAdmin, logoutAdmin } from '@/api/auth'
import type { Admin } from '@/api/types'

export const useAuthStore = defineStore('auth', () => {
  const adminId = ref<number | null>(null)
  const username = ref('')
  const authenticated = ref(false)
  let hydration: Promise<boolean> | null = null

  function setSession(admin: Admin) {
    adminId.value = admin.id
    username.value = admin.username
    authenticated.value = true
  }

  function clearSession() {
    adminId.value = null
    username.value = ''
    authenticated.value = false
    hydration = null
  }

  function hydrate(): Promise<boolean> {
    if (hydration) return hydration
    const pending = getAdminMe()
      .then((admin) => {
        setSession(admin)
        return true
      })
      .catch(() => {
        clearSession()
        return false
      })
      .finally(() => {
        if (hydration === pending) {
          hydration = null
        }
      })
    hydration = pending
    return pending
  }

  async function login(name: string, password: string): Promise<void> {
    const admin = await loginAdmin(name, password)
    setSession(admin)
  }

  async function initialize(name: string, password: string): Promise<void> {
    setSession(await initializeAdmin(name, password))
  }

  async function logout(): Promise<void> {
    try {
      await logoutAdmin()
    } finally {
      clearSession()
    }
  }

  return { adminId, username, authenticated, hydrate, login, initialize, logout, clearSession }
})
