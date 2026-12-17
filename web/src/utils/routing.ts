import type { RoutingExit, RoutingRule } from '@/api/types'

function stringList(value: unknown): string[] {
  return Array.isArray(value) ? value.filter((item): item is string => typeof item === 'string') : []
}

function normalizeExit(value: unknown): RoutingExit {
  if (value && typeof value === 'object' && !Array.isArray(value) && 'type' in value) {
    return { ...(value as RoutingExit) }
  }
  return { type: 'direct' }
}

export function normalizeRoutingRule(value: unknown): RoutingRule {
  const rule = value && typeof value === 'object' && !Array.isArray(value) ? (value as Partial<RoutingRule>) : {}
  return {
    exit: normalizeExit(rule.exit),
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
