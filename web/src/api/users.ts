import { request } from './http'
import type {
  BatchUserDeleteResult,
  BatchUserStatusResult,
  CreateUserInput,
  OnlineDevices,
  Paged,
  Subscription,
  TrafficQueryParams,
  TrafficSeries,
  UpdateUserInput,
  User,
  UserCreated,
  UserDetail,
  UserExpiryFilter,
  UserNodes,
  UserStatus,
} from './types'

export type UserSortBy = 'id' | 'username' | 'traffic' | 'expires_at' | 'online_count' | 'created_at'

export interface UserListParams {
  query?: string
  status?: UserStatus
  expiry?: UserExpiryFilter
  groupId?: number
  online?: boolean
  expiringDays?: number
  nearQuota?: boolean
  sortBy?: UserSortBy
  sortDir?: 'asc' | 'desc'
  page?: number
  pageSize?: number
}

export function getUserSubscription(userId: number): Promise<Subscription> {
  return request<Subscription>(`/api/users/${userId}/subscription`)
}

export function createUserSubscription(userId: number): Promise<Subscription> {
  return request<Subscription>(`/api/users/${userId}/subscription`, { method: 'POST' })
}

export function rotateUserSubscription(userId: number): Promise<Subscription> {
  return request<Subscription>(`/api/users/${userId}/subscription/rotate`, { method: 'POST' })
}

export type UserTrafficParams = TrafficQueryParams

export function listUsers(params: UserListParams = {}): Promise<Paged<User>> {
  return request<Paged<User>>('/api/users', {
    query: {
      query: params.query,
      status: params.status,
      expiry: params.expiry,
      group_id: params.groupId,
      online: params.online,
      expiring_days: params.expiringDays,
      near_quota: params.nearQuota,
      sort_by: params.sortBy,
      sort_dir: params.sortDir,
      page: params.page,
      page_size: params.pageSize,
    },
  })
}

export function getUser(userId: number): Promise<UserDetail> {
  return request<UserDetail>(`/api/users/${userId}`)
}

export function createUser(input: CreateUserInput): Promise<UserCreated> {
  return request<UserCreated>('/api/users', { method: 'POST', body: input })
}

export function updateUser(userId: number, input: UpdateUserInput): Promise<UserDetail> {
  return request<UserDetail>(`/api/users/${userId}`, { method: 'PUT', body: input })
}

export async function deleteUser(userId: number): Promise<void> {
  await request<unknown>(`/api/users/${userId}`, { method: 'DELETE' })
}

export function batchSetStatus(ids: number[], status: UserStatus): Promise<BatchUserStatusResult> {
  return request<BatchUserStatusResult>('/api/users/batch-status', {
    method: 'POST',
    body: { ids, status },
  })
}

export function batchDeleteUsers(ids: number[]): Promise<BatchUserDeleteResult> {
  return request<BatchUserDeleteResult>('/api/users/batch-delete', {
    method: 'POST',
    body: { ids },
  })
}

export function batchExtendUsers(ids: number[], days: number): Promise<BatchUserStatusResult> {
  return request<BatchUserStatusResult>('/api/users/batch-extend', {
    method: 'POST',
    body: { ids, days },
  })
}

export function batchResetUsersTraffic(ids: number[]): Promise<BatchUserStatusResult> {
  return request<BatchUserStatusResult>('/api/users/batch-reset-traffic', {
    method: 'POST',
    body: { ids },
  })
}

export function batchAssignUsersGroup(
  ids: number[],
  groupId: number | null,
): Promise<BatchUserStatusResult> {
  return request<BatchUserStatusResult>('/api/users/batch-group', {
    method: 'POST',
    body: { ids, group_id: groupId },
  })
}

export function resetUserTraffic(userId: number): Promise<UserDetail> {
  return request<UserDetail>(`/api/users/${userId}/reset-traffic`, { method: 'POST' })
}

export function expireUserNow(userId: number): Promise<UserDetail> {
  return request<UserDetail>(`/api/users/${userId}/expire-now`, { method: 'POST' })
}

export function getUserNodes(userId: number): Promise<UserNodes> {
  return request<UserNodes>(`/api/users/${userId}/nodes`)
}

export function putUserNodes(userId: number, nodeIds: number[]): Promise<UserNodes> {
  return request<UserNodes>(`/api/users/${userId}/nodes`, {
    method: 'PUT',
    body: { node_ids: nodeIds },
  })
}

export function getUserDevices(userId: number): Promise<OnlineDevices> {
  return request<OnlineDevices>(`/api/users/${userId}/devices`)
}

export function getUserTraffic(
  userId: number,
  params: UserTrafficParams = {},
): Promise<TrafficSeries> {
  return request<TrafficSeries>(`/api/users/${userId}/traffic`, {
    query: {
      from: params.from,
      to: params.to,
      bucket: params.bucket,
    },
  })
}
