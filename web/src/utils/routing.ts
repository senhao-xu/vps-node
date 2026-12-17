import type { RoutingExit, RoutingRule } from '@/api/types'

function stringList(value: unknown): string[] {
  return Array.isArray(value) ? value.filter((item): item is string => typeof item === 'string') : []
}

function positiveInt(value: unknown): number {
  const parsed = typeof value === 'number'
    ? value
    : typeof value === 'string' && value.trim() !== ''
      ? Number(value)
      : NaN
  return Number.isInteger(parsed) && parsed > 0 ? parsed : 0
}

export function normalizeRoutingExit(value: unknown): RoutingExit {
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    return { type: 'direct' }
  }
  const exit = value as {
    type?: unknown
    node_id?: unknown
    custom_node_id?: unknown
    entry_key?: unknown
  }
  switch (exit.type) {
    case 'direct':
      return { type: 'direct' }
    case 'warp':
      return { type: 'warp' }
    case 'reject':
      return { type: 'reject' }
    case 'managed':
      return { type: 'managed', node_id: positiveInt(exit.node_id) }
    case 'custom':
      return {
        type: 'custom',
        custom_node_id: positiveInt(exit.custom_node_id),
        entry_key: typeof exit.entry_key === 'string' ? exit.entry_key : '',
      }
    default:
      return { type: 'direct' }
  }
}

/** Default exits cannot reject; stored reject values degrade to direct at render time. */
export function normalizeDefaultExit(value: unknown): RoutingExit {
  const exit = normalizeRoutingExit(value)
  return exit.type === 'reject' ? { type: 'direct' } : exit
}

export function normalizeRoutingRule(value: unknown): RoutingRule {
  const rule = value && typeof value === 'object' && !Array.isArray(value) ? (value as Partial<RoutingRule>) : {}
  return {
    exit: normalizeRoutingExit(rule.exit),
    domains_suffix: stringList(rule.domains_suffix),
    rule_sets: stringList(rule.rule_sets),
    geoip: stringList(rule.geoip),
    ip_cidr: stringList(rule.ip_cidr),
    ip_is_private: rule.ip_is_private === true,
  }
}

export function normalizeRoutingRules(value: unknown): RoutingRule[] {
  return Array.isArray(value) ? value.map(normalizeRoutingRule) : []
}
