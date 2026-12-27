// Resolve midnight on the target local calendar date, including across DST.
export function visitPeriodStart(days: number, now = new Date()): string {
  const start = new Date(now.getFullYear(), now.getMonth(), now.getDate() - days + 1)
  return start.toISOString().replace(/\.000Z$/, 'Z')
}

export function visitPeriodLabel(days: number): string {
  return days === 1 ? '当天' : `近 ${days} 天`
}
