import {
  request,
  requestBlob,
  requestUpload,
  type DownloadProgress,
  type UploadOptions,
} from '@/api/http'
import type { BackupPreview, BackupRestoreResult, SafetyBackupItem } from '@/api/types'

export function exportBackup(
  password: string,
  adminPassword: string,
  options?: {
    includeHistory?: boolean
    signal?: AbortSignal
    onProgress?: (progress: DownloadProgress) => void
  },
): Promise<Blob> {
  const body: Record<string, unknown> = {
    password,
    admin_password: adminPassword,
  }
  if (options?.includeHistory !== undefined) {
    body.include_history = options.includeHistory
  }
  return requestBlob('/api/backups/export', {
    method: 'POST',
    body,
    signal: options?.signal,
    onProgress: options?.onProgress,
  })
}

export function previewBackup(
  file: File,
  password: string,
  options?: UploadOptions,
): Promise<BackupPreview> {
  const body = new FormData()
  body.set('file', file)
  body.set('password', password)
  return requestUpload<BackupPreview>('/api/backups/preview', body, options)
}

export function cancelBackupPreview(confirmation: string): Promise<void> {
  return request<void>('/api/backups/preview', {
    method: 'DELETE',
    query: { confirmation },
  })
}

export function restoreBackup(
  password: string,
  adminPassword: string,
  confirmation: string,
): Promise<BackupRestoreResult> {
  return request<BackupRestoreResult>('/api/backups/restore', {
    method: 'POST',
    body: { password, admin_password: adminPassword, confirmation },
  })
}

export function listSafetyBackups(): Promise<{ items: SafetyBackupItem[] }> {
  return request<{ items: SafetyBackupItem[] }>('/api/backups/safety')
}

export function downloadSafetyBackup(
  name: string,
  options?: { signal?: AbortSignal; onProgress?: (progress: DownloadProgress) => void },
): Promise<Blob> {
  return requestBlob(`/api/backups/safety/${encodeURIComponent(name)}`, {
    method: 'GET',
    signal: options?.signal,
    onProgress: options?.onProgress,
  })
}

export function deleteSafetyBackup(name: string): Promise<void> {
  return request<void>(`/api/backups/safety/${encodeURIComponent(name)}`, { method: 'DELETE' })
}
