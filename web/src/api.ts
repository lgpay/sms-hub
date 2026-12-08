import type {
  APIKey,
  AdminUser,
  Channel,
  ChannelFilter,
  Device,
  ForwardLog,
  Message,
  SystemSettings,
} from './types'

export class ApiError extends Error {
  status: number
  constructor(status: number, message: string) {
    super(message)
    this.status = status
  }
}

let onUnauthorized: (() => void) | null = null

export function setUnauthorizedHandler(fn: () => void) {
  onUnauthorized = fn
}

async function request<T>(url: string, init?: RequestInit): Promise<T> {
  const res = await fetch(url, {
    credentials: 'same-origin',
    headers: {
      'Content-Type': 'application/json',
      ...(init?.headers ?? {}),
    },
    ...init,
  })
  const data = await res.json().catch(() => ({}))
  if (!res.ok) {
    if (res.status === 401 && onUnauthorized && !url.startsWith('/api/auth/login')) {
      onUnauthorized()
    }
    throw new ApiError(res.status, data?.error || `请求失败 (${res.status})`)
  }
  return data as T
}

export const api = {
  me: () => request<{ user: AdminUser }>('/api/auth/me'),
  login: (username: string, password: string) =>
    request<{ user: AdminUser }>('/api/auth/login', {
      method: 'POST',
      body: JSON.stringify({ username, password }),
    }),
  logout: () => request<{ ok: boolean }>('/api/auth/logout', { method: 'POST' }),
  changePassword: (current_password: string, new_password: string) =>
    request<{ ok: boolean }>('/api/admin/password', {
      method: 'POST',
      body: JSON.stringify({ current_password, new_password }),
    }),

  listDevices: () => request<{ items: Device[] }>('/api/admin/devices'),
  createDevice: (name: string) =>
    request<{ device: Device; token: string }>('/api/admin/devices', {
      method: 'POST',
      body: JSON.stringify({ name }),
    }),
  updateDevice: (
    id: string,
    payload: { name?: string; enabled?: boolean; sim_aliases?: Record<number, string> }
  ) =>
    request<{ device: Device }>(`/api/admin/devices/${encodeURIComponent(id)}`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),
  resetDeviceToken: (id: string) =>
    request<{ device: Device; token: string }>(
      `/api/admin/devices/${encodeURIComponent(id)}/reset-token`,
      { method: 'POST' }
    ),
  deleteDevice: (id: string) =>
    request<{ ok: boolean }>(`/api/admin/devices/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    }),

  listMessages: (params: {
    device_id?: string
    slot?: number
    direction?: string
    address?: string
    q?: string
    limit?: number
    offset?: number
  }) => {
    const sp = new URLSearchParams()
    if (params.device_id) sp.set('device_id', params.device_id)
    if (params.slot) sp.set('slot', String(params.slot))
    if (params.direction) sp.set('direction', params.direction)
    if (params.address) sp.set('address', params.address)
    if (params.q) sp.set('q', params.q)
    sp.set('limit', String(params.limit ?? 100))
    sp.set('offset', String(params.offset ?? 0))
    return request<{ items: Message[]; total: number; limit: number; offset: number }>(
      `/api/admin/messages?${sp.toString()}`
    )
  },
  deleteMessage: (id: string) =>
    request<{ ok: boolean; deleted: number }>(`/api/admin/messages/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    }),
  batchDeleteMessages: (ids: string[]) =>
    request<{ ok: boolean; deleted: number }>('/api/admin/messages/batch-delete', {
      method: 'POST',
      body: JSON.stringify({ ids }),
    }),

  listChannels: () => request<{ items: Channel[] }>('/api/admin/channels'),
  createChannel: (payload: {
    name: string
    type: string
    enabled: boolean
    device_scope: 'all' | string[]
    filter?: ChannelFilter
    config: unknown
  }) =>
    request<{ channel: Channel }>('/api/admin/channels', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  updateChannel: (
    id: string,
    payload: {
      name?: string
      enabled?: boolean
      device_scope?: 'all' | string[]
      filter?: ChannelFilter
      config?: unknown
    }
  ) =>
    request<{ channel: Channel }>(`/api/admin/channels/${encodeURIComponent(id)}`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),
  deleteChannel: (id: string) =>
    request<{ ok: boolean }>(`/api/admin/channels/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    }),
  testChannel: (id: string) =>
    request<{ ok: boolean; error?: string; log: ForwardLog }>(
      `/api/admin/channels/${encodeURIComponent(id)}/test`,
      { method: 'POST' }
    ),
  listForwardLogs: (channel_id = '', limit = 50) => {
    const sp = new URLSearchParams({ limit: String(limit) })
    if (channel_id) sp.set('channel_id', channel_id)
    return request<{ items: ForwardLog[] }>(`/api/admin/forward-logs?${sp.toString()}`)
  },

  listAPIKeys: () => request<{ items: APIKey[] }>('/api/admin/api-keys'),
  createAPIKey: (name: string) =>
    request<{ api_key: APIKey; key: string }>('/api/admin/api-keys', {
      method: 'POST',
      body: JSON.stringify({ name }),
    }),
  updateAPIKey: (id: string, payload: { name?: string; enabled?: boolean }) =>
    request<{ api_key: APIKey }>(`/api/admin/api-keys/${encodeURIComponent(id)}`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),
  deleteAPIKey: (id: string) =>
    request<{ ok: boolean }>(`/api/admin/api-keys/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    }),

  getSettings: () => request<SystemSettings>('/api/admin/settings'),
  updateSettings: (payload: SystemSettings) =>
    request<SystemSettings & { pruned: number }>('/api/admin/settings', {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),
}
