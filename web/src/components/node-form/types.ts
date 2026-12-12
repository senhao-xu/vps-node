/** Exit-chain mode picked by the 出口模式 segmented control. */
export type ChainMode = 'direct' | 'managed' | 'custom'

/** Mutually-exclusive chain fields submitted with create/update. */
export type ChainPayload = {
  chain_node_id: number | null
  chain_custom_node_id?: number | null
  chain_custom_entry_key?: string
}
