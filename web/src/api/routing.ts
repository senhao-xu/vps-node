import { request } from './http'
import type {
  CreateRoutingRuleSetInput,
  ReorderRoutingRuleSetsInput,
  RoutingRuleSet,
} from './types'

export function listRoutingRuleSets(): Promise<RoutingRuleSet[]> {
  return request<{ items: RoutingRuleSet[] }>('/api/routing-rulesets').then((r) => r.items)
}

export function getRoutingRuleSet(id: number): Promise<RoutingRuleSet> {
  return request<RoutingRuleSet>(`/api/routing-rulesets/${id}`)
}

export function createRoutingRuleSet(input: CreateRoutingRuleSetInput): Promise<RoutingRuleSet> {
  return request<RoutingRuleSet>('/api/routing-rulesets', { method: 'POST', body: input })
}

export function updateRoutingRuleSet(id: number, input: CreateRoutingRuleSetInput): Promise<RoutingRuleSet> {
  return request<RoutingRuleSet>(`/api/routing-rulesets/${id}`, { method: 'PUT', body: input })
}

export function deleteRoutingRuleSet(id: number): Promise<void> {
  return request<void>(`/api/routing-rulesets/${id}`, { method: 'DELETE' })
}

export function reorderRoutingRuleSets(input: ReorderRoutingRuleSetsInput): Promise<void> {
  return request<void>('/api/routing-rulesets/order', { method: 'PUT', body: input })
}
