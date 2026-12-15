export type QueryValue = string | number | boolean | null | undefined
export type Query = Record<string, QueryValue>

export type RequestMethod = 'GET' | 'POST' | 'PUT' | 'DELETE'

export class ApiError extends Error {
  readonly status: number
  readonly code: string

  constructor(status: number, code: string, message: string) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.code = code
  }
}

export interface RequestOptions {
  method?: RequestMethod
  query?: Query
  body?: unknown
  authRedirect?: boolean
}

let unauthorizedHandler: (() => void) | null = null

export function setUnauthorizedHandler(handler: (() => void) | null): void {
  unauthorizedHandler = handler
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null
}

function buildUrl(path: string, query: Query | undefined): string {
  const url = new URL(path, window.location.origin)
  if (query) {
    for (const [key, value] of Object.entries(query)) {
      if (value === undefined || value === null || value === '') continue
      url.searchParams.set(key, String(value))
    }
  }
  return url.toString()
}

async function send(path: string, options: RequestOptions): Promise<Response> {
  let response: Response
  try {
    const body = options.body instanceof FormData ? options.body : JSON.stringify(options.body)
    response = await fetch(buildUrl(path, options.query), {
      method: options.method ?? 'GET',
      headers: typeof body === 'string' ? { 'Content-Type': 'application/json' } : undefined,
      body,
      credentials: 'include',
    })
  } catch {
    throw new ApiError(0, 'network_error', '网络连接失败，请稍后重试')
  }

  if (!response.ok) {
    const payload: unknown = await response.json().catch(() => undefined)
    const err = isRecord(payload) ? payload['error'] : undefined
    const errRecord = isRecord(err) ? err : undefined
    const code = typeof errRecord?.['code'] === 'string' ? errRecord['code'] : 'unknown_error'
    const message =
      typeof errRecord?.['message'] === 'string'
        ? errRecord['message']
        : `请求失败（HTTP ${response.status}）`
    if (response.status === 401 && options.authRedirect !== false) {
      unauthorizedHandler?.()
    }
    throw new ApiError(response.status, code, message)
  }
  return response
}

export async function request<T>(path: string, options: RequestOptions = {}): Promise<T> {
  const response = await send(path, options)
  let text: string
  try {
    text = await response.text()
  } catch {
    throw new ApiError(response.status, 'bad_response', '响应数据读取失败')
  }
  try {
    return (text ? JSON.parse(text) : undefined) as T
  } catch {
    throw new ApiError(response.status, 'bad_response', '响应数据格式错误')
  }
}

export async function requestBlob(path: string, options: RequestOptions): Promise<Blob> {
  const response = await send(path, options)
  if (response.headers.get('Content-Type')?.split(';')[0] !== 'application/octet-stream') {
    throw new ApiError(response.status, 'bad_response', '下载文件格式错误')
  }
  const file = await response.blob().catch(() => null)
  if (!file?.size) throw new ApiError(response.status, 'bad_response', '下载文件读取失败')
  return file
}

export function errorMessage(error: unknown): string {
  if (error instanceof ApiError) return error.message
  if (error instanceof Error) return error.message
  return '未知错误'
}
