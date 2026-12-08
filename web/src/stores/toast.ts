import { ref } from 'vue'
import { defineStore } from 'pinia'

export interface ToastItem {
  id: number
  message: string
  tone: 'default' | 'success' | 'danger'
}

export const useToastStore = defineStore('toast', () => {
  const items = ref<ToastItem[]>([])
  let nextId = 1

  function show(message: string, tone: ToastItem['tone'] = 'default', durationMs = 2400) {
    const id = nextId++
    items.value.push({ id, message, tone })
    window.setTimeout(() => {
      dismiss(id)
    }, durationMs)
  }

  function dismiss(id: number) {
    items.value = items.value.filter((item) => item.id !== id)
  }

  return { items, show, dismiss }
})
