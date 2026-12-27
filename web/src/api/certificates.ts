import { request } from './http'
import type { TLSCertificate, TLSCertificateApplyError } from './types'

export function listCertificates(): Promise<{ items: TLSCertificate[] }> {
  return request<{ items: TLSCertificate[] }>('/api/certificates')
}

export function createCertificate(input: {
  name: string
  certificate: string
  private_key: string
}): Promise<TLSCertificate> {
  return request<TLSCertificate>('/api/certificates', { method: 'POST', body: input })
}

export function updateCertificate(
  id: number,
  input: {
    name?: string
    certificate?: string
    private_key?: string
    sync_nodes?: boolean
  },
): Promise<{
  certificate: TLSCertificate
  synced_nodes: number
  failed_nodes: TLSCertificateApplyError[]
}> {
  return request(`/api/certificates/${id}`, { method: 'PUT', body: input })
}

export function applyCertificate(
  id: number,
  nodeIds?: number[],
): Promise<{
  applied: number
  failed: TLSCertificateApplyError[]
}> {
  return request(`/api/certificates/${id}/apply`, {
    method: 'POST',
    body: nodeIds && nodeIds.length > 0 ? { node_ids: nodeIds } : {},
  })
}

export async function deleteCertificate(id: number): Promise<void> {
  await request<unknown>(`/api/certificates/${id}`, { method: 'DELETE' })
}
