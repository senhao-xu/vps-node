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
  signal?: AbortSignal
}

export interface UploadProgress {
  loaded: number
  total: number
  percent: number
}

export type DownloadProgress = UploadProgress

export interface DownloadOptions extends RequestOptions {
  onProgress?: (progress: DownloadProgress) => void
}

export interface UploadOptions {
  query?: Query
  authRedirect?: boolean
  signal?: AbortSignal
  onProgress?: (progress: UploadProgress) => void
  onUploadComplete?: () => void
}

let unauthorizedHandler: (() => void) | null = null

export function setUnauthorizedHandler(handler: (() => void) | null): void {
  unauthorizedHandler = handler
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null
}

function isAbortError(cause: unknown, signal?: AbortSignal): boolean {
  if (signal?.aborted) return true
  return cause instanceof Error && cause.name === 'AbortError'
}

function createHttpError(status: number, payload: unknown, authRedirect?: boolean): ApiError {
  const err = isRecord(payload) ? payload['error'] : undefined
  const errRecord = isRecord(err) ? err : undefined
  const hasApiMessage = typeof errRecord?.['message'] === 'string'
  let code = typeof errRecord?.['code'] === 'string' ? errRecord['code'] : 'unknown_error'
  let message = hasApiMessage ? (errRecord['message'] as string) : `请求失败（HTTP ${status}）`
  if (!hasApiMessage) {
    if (status === 413) {
      code = 'payload_too_large'
      message =
        '上传文件超过网关或反向代理的大小限制（HTTP 413）。请检查 Nginx（client_max_body_size）或 CDN（如 Cloudflare 100 MiB 上限）等前置代理配置。'
    } else if (status === 504) {
      code = 'gateway_timeout'
      message =
        '网关或反向代理等待超时（HTTP 504）。大文件处理耗时较长，请检查反向代理超时配置（如 Nginx proxy_read_timeout）。'
    }
  }
  if (status === 401 && authRedirect !== false) {
    unauthorizedHandler?.()
  }
  return new ApiError(status, code, message)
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
      signal: options.signal,
    })
  } catch (cause) {
    if (isAbortError(cause, options.signal)) {
      throw new ApiError(0, 'aborted', '已取消操作')
    }
    throw new ApiError(0, 'network_error', '网络连接失败，请稍后重试')
  }

  if (!response.ok) {
    const payload: unknown = await response.json().catch(() => undefined)
    throw createHttpError(response.status, payload, options.authRedirect)
  }
  return response
}

export async function request<T>(path: string, options: RequestOptions = {}): Promise<T> {
  const response = await send(path, options)
  let text: string
  try {
    text = await response.text()
  } catch (cause) {
    if (isAbortError(cause, options.signal)) {
      throw new ApiError(0, 'aborted', '已取消操作')
    }
    throw new ApiError(response.status, 'bad_response', '响应数据读取失败')
  }
  try {
    return (text ? JSON.parse(text) : undefined) as T
  } catch {
    throw new ApiError(response.status, 'bad_response', '响应数据格式错误')
  }
}

export function requestUpload<T>(
  path: string,
  body: FormData,
  options: UploadOptions = {},
): Promise<T> {
  if (typeof XMLHttpRequest === 'undefined') {
    return request<T>(path, {
      method: 'POST',
      query: options.query,
      body,
      authRedirect: options.authRedirect,
      signal: options.signal,
    })
  }
  if (options.signal?.aborted) {
    return Promise.reject(new ApiError(0, 'aborted', '已取消操作'))
  }

  return new Promise<T>((resolve, reject) => {
    const xhr = new XMLHttpRequest()
    let uploadDone = false
    const onAbort = () => xhr.abort()
    const cleanup = () => options.signal?.removeEventListener('abort', onAbort)

    options.signal?.addEventListener('abort', onAbort, { once: true })
    xhr.open('POST', buildUrl(path, options.query))
    xhr.withCredentials = true

    xhr.upload.onprogress = event => {
      const total = event.lengthComputable && event.total > 0 ? event.total : 0
      const percent = total > 0 ? Math.min(100, (event.loaded / total) * 100) : 0
      options.onProgress?.({ loaded: event.loaded, total, percent })
    }

    xhr.upload.onload = () => {
      if (!uploadDone) {
        uploadDone = true
        options.onUploadComplete?.()
      }
    }

    xhr.onload = () => {
      cleanup()
      const text = xhr.responseText
      if (xhr.status < 200 || xhr.status >= 300) {
        let payload: unknown
        try {
          payload = text ? JSON.parse(text) : undefined
        } catch {
          payload = undefined
        }
        reject(createHttpError(xhr.status, payload, options.authRedirect))
        return
      }
      try {
        resolve((text ? JSON.parse(text) : undefined) as T)
      } catch {
        reject(new ApiError(xhr.status, 'bad_response', '响应数据格式错误'))
      }
    }

    xhr.onerror = () => {
      cleanup()
      reject(new ApiError(0, 'network_error', '网络连接失败，请稍后重试'))
    }

    xhr.ontimeout = () => {
      cleanup()
      reject(new ApiError(0, 'network_error', '请求超时，请稍后重试'))
    }

    xhr.onabort = () => {
      cleanup()
      reject(new ApiError(0, 'aborted', '已取消操作'))
    }

    xhr.send(body)
  })
}

export async function requestBlob(path: string, options: DownloadOptions): Promise<Blob> {
  if (!options.onProgress || typeof XMLHttpRequest === 'undefined') {
    const response = await send(path, options)
    if (response.headers.get('Content-Type')?.split(';')[0]?.trim().toLowerCase() !== 'application/octet-stream') {
      throw new ApiError(response.status, 'bad_response', '下载文件格式错误')
    }
    let file: Blob | null
    try {
      file = await response.blob()
    } catch (cause) {
      if (isAbortError(cause, options.signal)) {
        throw new ApiError(0, 'aborted', '已取消操作')
      }
      file = null
    }
    if (!file?.size) throw new ApiError(response.status, 'bad_response', '下载文件读取失败')
    return file
  }
  if (options.signal?.aborted) {
    throw new ApiError(0, 'aborted', '已取消操作')
  }

  return new Promise<Blob>((resolve, reject) => {
    const xhr = new XMLHttpRequest()
    const onAbort = () => xhr.abort()
    const cleanup = () => options.signal?.removeEventListener('abort', onAbort)

    options.signal?.addEventListener('abort', onAbort, { once: true })
    xhr.open(options.method ?? 'GET', buildUrl(path, options.query))
    xhr.withCredentials = true
    xhr.responseType = 'blob'

    let payloadBody: FormData | string | null = null
    if (options.body instanceof FormData) {
      payloadBody = options.body
    } else if (options.body !== undefined) {
      payloadBody = JSON.stringify(options.body)
      xhr.setRequestHeader('Content-Type', 'application/json')
    }

    xhr.onprogress = event => {
      if (xhr.status < 200 || xhr.status >= 300) return
      const total = event.lengthComputable && event.total > 0 ? event.total : 0
      const percent = total > 0 ? Math.min(100, (event.loaded / total) * 100) : 0
      options.onProgress?.({ loaded: event.loaded, total, percent })
    }

    xhr.onload = () => {
      cleanup()
      const blob = xhr.response instanceof Blob ? xhr.response : null
      if (xhr.status < 200 || xhr.status >= 300) {
        const readErr = blob ? blob.text().catch(() => '') : Promise.resolve('')
        void readErr.then(text => {
          let payload: unknown
          try {
            payload = text ? JSON.parse(text) : undefined
          } catch {
            payload = undefined
          }
          reject(createHttpError(xhr.status, payload, options.authRedirect))
        })
        return
      }
      if (xhr.getResponseHeader('Content-Type')?.split(';')[0]?.trim().toLowerCase() !== 'application/octet-stream') {
        reject(new ApiError(xhr.status, 'bad_response', '下载文件格式错误'))
        return
      }
      if (!blob?.size) {
        reject(new ApiError(xhr.status, 'bad_response', '下载文件读取失败'))
        return
      }
      resolve(blob)
    }

    xhr.onerror = () => {
      cleanup()
      reject(new ApiError(0, 'network_error', '网络连接失败，请稍后重试'))
    }

    xhr.ontimeout = () => {
      cleanup()
      reject(new ApiError(0, 'network_error', '请求超时，请稍后重试'))
    }

    xhr.onabort = () => {
      cleanup()
      reject(new ApiError(0, 'aborted', '已取消操作'))
    }

    xhr.send(payloadBody)
  })
}

export function errorMessage(error: unknown): string {
  if (error instanceof ApiError) return error.message
  if (error instanceof Error) return error.message
  return '未知错误'
}
