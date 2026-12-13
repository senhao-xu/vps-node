/** Exit mode picked by the 出口模式 segmented control. */
export type ChainMode = 'direct' | 'managed' | 'custom' | 'warp'

/** Mutually-exclusive chain fields submitted with create/update. */
export type ChainPayload = {
  chain_node_id: number | null
  chain_custom_node_id?: number | null
  chain_custom_entry_key?: string
  chain_warp_account_id?: number | null
}

export type { EgressPolicy, EgressRule } from '@/api/types'
import type { EgressRule } from '@/api/types'

export function emptyEgressRule(): EgressRule {
  return { exit: 'warp', domains_suffix: [], rule_sets: [], geoip: [], ip_cidr: [], ip_is_private: false }
}
