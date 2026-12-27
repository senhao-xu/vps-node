import { request } from './http'
import type { Paged, TopHost, Visit } from './types'

interface VisitScope {
  userId?: number
  serverId?: number
  nodeId?: number
  host?: string
  from?: string | null
  to?: string | null
}

export interface VisitListParams extends VisitScope {
  /** Service range key; restricts the list to IP records inside that service's ranges. */
  service?: string
  page?: number
  pageSize?: number
}

export interface TopHostParams extends VisitScope {
  /** Legacy UTC calendar days, used only without an explicit range. */
  days?: number
  limit?: number
  metric?: 'hits' | 'traffic'
}

function scopeQuery(params: VisitScope) {
  return {
    user_id: params.userId,
    server_id: params.serverId,
    node_id: params.nodeId,
    host: params.host,
    from: params.from,
    to: params.to,
  }
}

function listQuery(params: VisitListParams) {
  return {
    ...scopeQuery(params),
    service: params.service,
    page: params.page,
    page_size: params.pageSize,
  }
}

export function listVisits(params: VisitListParams = {}): Promise<Paged<Visit>> {
  return request<Paged<Visit>>('/api/visits', { query: listQuery(params) })
}

export function getUserVisits(userId: number, params: VisitListParams = {}): Promise<Paged<Visit>> {
  return request<Paged<Visit>>(`/api/users/${userId}/visits`, { query: listQuery(params) })
}

export function getServerVisits(
  serverId: number,
  params: VisitListParams = {},
): Promise<Paged<Visit>> {
  return request<Paged<Visit>>(`/api/servers/${serverId}/visits`, { query: listQuery(params) })
}

export function getTopHosts(params: TopHostParams = {}): Promise<Paged<TopHost>> {
  return request<Paged<TopHost>>('/api/visits/top', {
    query: {
      ...scopeQuery(params),
      days: params.from || params.to ? undefined : params.days,
      limit: params.limit,
      metric: params.metric,
    },
  })
}
