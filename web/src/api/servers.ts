import { request } from './http'
import type {
  AgentKeyResult,
  AgentUpdateRequest,
  AgentUpdateResult,
  CreateServerInput,
  CreateServerResult,
  Paged,
  Server,
  ServerDetail,
  TrafficQueryParams,
  TrafficSeries,
  UpdateServerInput,
} from './types'

export function listServers(params: { page?: number; pageSize?: number } = {}): Promise<Paged<Server>> {
  return request<Paged<Server>>('/api/servers', {
    query: { page: params.page, page_size: params.pageSize },
  })
}

export function getServer(serverId: number): Promise<ServerDetail> {
  return request<ServerDetail>(`/api/servers/${serverId}`)
}

export function queueAgentUpdates(input: AgentUpdateRequest): Promise<AgentUpdateResult> {
  return request<AgentUpdateResult>('/api/servers/agent-updates', { method: 'POST', body: input })
}

export function getServerTraffic(
  serverId: number,
  params: TrafficQueryParams = {},
): Promise<TrafficSeries> {
  return request<TrafficSeries>(`/api/servers/${serverId}/traffic`, {
    query: { from: params.from, to: params.to, bucket: params.bucket },
  })
}

export function createServer(input: CreateServerInput): Promise<CreateServerResult> {
  return request<CreateServerResult>('/api/servers', { method: 'POST', body: input })
}

export function updateServer(serverId: number, input: UpdateServerInput): Promise<Server> {
  return request<Server>(`/api/servers/${serverId}`, { method: 'PUT', body: input })
}

export async function deleteServer(serverId: number): Promise<void> {
  await request<unknown>(`/api/servers/${serverId}`, { method: 'DELETE' })
}

export function getAgentKey(serverId: number): Promise<AgentKeyResult> {
  return request<AgentKeyResult>(`/api/servers/${serverId}/agent-key`)
}

export function generateAgentKey(serverId: number): Promise<AgentKeyResult> {
  return request<AgentKeyResult>(`/api/servers/${serverId}/agent-key`, { method: 'POST' })
}

export function refreshServerPublicIp(serverId: number): Promise<{ queued: boolean }> {
  return request<{ queued: boolean }>(`/api/servers/${serverId}/public-ip/refresh`, { method: 'POST' })
}

export async function reorderServers(ids: number[]): Promise<void> {
  await request<unknown>('/api/servers/order', { method: 'PUT', body: { ids } })
}
