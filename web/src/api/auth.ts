import { ApiError, request } from './http'
import type { Admin, SetupStatus } from './types'

interface AdminEnvelope {
  admin: Admin
}

export async function getSetupStatus(): Promise<SetupStatus> {
  const status = await request<SetupStatus>('/api/setup/status', { authRedirect: false })
  if (typeof status?.required !== 'boolean') {
    throw new ApiError(200, 'bad_response', '无法确认面板初始化状态')
  }
  return status
}

export async function initializeAdmin(username: string, password: string): Promise<Admin> {
  const res = await request<AdminEnvelope>('/api/setup/initialize', {
    method: 'POST',
    body: { username, password },
    authRedirect: false,
  })
  return res.admin
}

export async function loginAdmin(username: string, password: string): Promise<Admin> {
  const res = await request<AdminEnvelope>('/api/admin/login', {
    method: 'POST',
    body: { username, password },
    authRedirect: false,
  })
  return res.admin
}

export async function logoutAdmin(): Promise<void> {
  await request<unknown>('/api/admin/logout', { method: 'POST', authRedirect: false })
}

export async function getAdminMe(): Promise<Admin> {
  const res = await request<AdminEnvelope>('/api/admin/me', { authRedirect: false })
  return res.admin
}

export async function changeAdminPassword(currentPassword: string, newPassword: string): Promise<void> {
  await request<{ ok: boolean }>('/api/admin/password', {
    method: 'PUT',
    body: { current_password: currentPassword, new_password: newPassword },
  })
}
