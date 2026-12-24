import { request, requestBlob, requestUpload, type UploadOptions } from '@/api/http'
import type { BackupPreview, BackupRestoreResult } from '@/api/types'

export function exportBackup(
  password: string,
  adminPassword: string,
  options?: { signal?: AbortSignal },
): Promise<Blob> {
  return requestBlob('/api/backups/export', {
    method: 'POST',
    body: { password, admin_password: adminPassword },
    signal: options?.signal,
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
