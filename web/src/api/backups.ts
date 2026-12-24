import { requestBlob, requestUpload, type UploadOptions } from '@/api/http'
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

function backupUpload(file: File, password: string) {
  const body = new FormData()
  body.set('file', file)
  body.set('password', password)
  return body
}

export function previewBackup(
  file: File,
  password: string,
  options?: UploadOptions,
): Promise<BackupPreview> {
  return requestUpload<BackupPreview>(
    '/api/backups/preview',
    backupUpload(file, password),
    options,
  )
}

export function restoreBackup(
  file: File,
  password: string,
  adminPassword: string,
  confirmation: string,
  options?: UploadOptions,
): Promise<BackupRestoreResult> {
  const body = backupUpload(file, password)
  body.set('admin_password', adminPassword)
  body.set('confirmation', confirmation)
  return requestUpload<BackupRestoreResult>('/api/backups/restore', body, options)
}
