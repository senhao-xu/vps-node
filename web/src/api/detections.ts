import { request } from './http'
import type { DetectionRun, DetectionType, DetectionsOverview, RunDetectionInput } from './types'

export function getServerDetections(serverId: number): Promise<DetectionsOverview> {
  return request<DetectionsOverview>(`/api/servers/${serverId}/detections`)
}

export function runServerDetection(
  serverId: number,
  type: DetectionType,
  input: RunDetectionInput = {},
): Promise<DetectionRun> {
  return request<DetectionRun>(`/api/servers/${serverId}/detections/${type}/run`, {
    method: 'POST',
    body: input,
  })
}
