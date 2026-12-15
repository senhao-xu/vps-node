import { request, requestBlob } from '@/api/http'
import type { BackupPreview, BackupRestoreResult } from '@/api/types'

export function exportBackup(password: string, adminPassword: string): Promise<Blob> {
  return requestBlob('/api/backups/export', {
    method: 'POST',
    body: { password, admin_password: adminPassword },
  })
}

function backupUpload(file: File, password: string) {
  const body = new FormData()
  body.set('file', file)
  body.set('password', password)
  return body
}

export function previewBackup(file: File, password: string): Promise<BackupPreview> {
  return request<BackupPreview>('/api/backups/preview', {
    method: 'POST',
    body: backupUpload(file, password),
  })
}

export function restoreBackup(
  file: File,
  password: string,
  adminPassword: string,
  confirmation: string,
): Promise<BackupRestoreResult> {
  const body = backupUpload(file, password)
  body.set('admin_password', adminPassword)
  body.set('confirmation', confirmation)
  return request<BackupRestoreResult>('/api/backups/restore', { method: 'POST', body })
}
