import { request } from './http'
import type { Group, GroupInput, GroupUsers, UserGroups } from './types'

export function listGroups(): Promise<{ items: Group[] }> {
  return request<{ items: Group[] }>('/api/groups')
}

export function createGroup(input: GroupInput): Promise<Group> {
  return request<Group>('/api/groups', { method: 'POST', body: input })
}

export function updateGroup(groupId: number, input: GroupInput): Promise<Group> {
  return request<Group>(`/api/groups/${groupId}`, { method: 'PUT', body: input })
}

export async function deleteGroup(groupId: number): Promise<void> {
  await request<unknown>(`/api/groups/${groupId}`, { method: 'DELETE' })
}

export function getGroupUsers(groupId: number): Promise<GroupUsers> {
  return request<GroupUsers>(`/api/groups/${groupId}/users`)
}

export function putGroupUsers(groupId: number, userIds: number[]): Promise<GroupUsers> {
  return request<GroupUsers>(`/api/groups/${groupId}/users`, {
    method: 'PUT',
    body: { user_ids: userIds },
  })
}

export function getUserGroups(userId: number): Promise<UserGroups> {
  return request<UserGroups>(`/api/users/${userId}/groups`)
}

export function putUserGroups(userId: number, groupIds: number[]): Promise<UserGroups> {
  return request<UserGroups>(`/api/users/${userId}/groups`, {
    method: 'PUT',
    body: { group_ids: groupIds },
  })
}
