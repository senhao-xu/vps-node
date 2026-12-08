import { request } from './http'
import type {
  Dashboard,
  DashboardUserTraffic,
  DashboardUserTrafficRange,
  TrafficQueryParams,
  TrafficSeries,
} from './types'

export function getDashboard(): Promise<Dashboard> {
  return request<Dashboard>('/api/dashboard')
}

export function getDashboardUserTraffic(
  range: DashboardUserTrafficRange,
): Promise<DashboardUserTraffic> {
  return request<DashboardUserTraffic>('/api/dashboard/user-traffic', { query: { range } })
}

export function getDashboardTraffic(params: TrafficQueryParams = {}): Promise<TrafficSeries> {
  return request<TrafficSeries>('/api/dashboard/traffic', {
    query: { from: params.from, to: params.to, bucket: params.bucket },
  })
}
