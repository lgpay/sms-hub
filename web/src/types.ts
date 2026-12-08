export interface AdminUser {
  id: string
  username: string
  created_at: number
}

export interface SimInfo {
  slot: number
  sub_id: number
  carrier: string
  number: string
  alias?: string
}

export interface Device {
  id: string
  name: string
  enabled: boolean
  model: string
  android_version: string
  app_version: string
  sims: SimInfo[]
  last_seen_at: number
  created_at: number
}

export interface Message {
  id: string
  device_id: string
  device_name?: string
  sim_alias?: string
  client_msg_id?: string
  direction: 'in' | 'out'
  slot: number
  carrier: string
  address: string
  body: string
  status: 'received' | 'pending' | 'sent' | 'failed'
  error_msg?: string
  msg_time: number
  created_at: number
}

export type ChannelType = 'wecom_app' | 'feishu_app' | 'webhook'

export interface WeComConfig {
  corp_id: string
  corp_secret: string
  agent_id: number | string
  to_user: string
  msg_type: 'text' | 'markdown'
}

export interface FeishuConfig {
  app_id: string
  app_secret: string
  receive_id_type: 'open_id' | 'user_id' | 'chat_id'
  receive_id: string
  msg_type: 'interactive' | 'post'
}

export interface WebhookConfig {
  url: string
  secret: string
  headers?: Record<string, string>
}

export interface ChannelFilter {
  only_otp: boolean
  include_keywords: string[]
  exclude_keywords: string[]
  include_senders: string[]
  exclude_senders: string[]
}

export interface Channel {
  id: string
  name: string
  type: ChannelType
  enabled: boolean
  device_scope: 'all' | string[]
  filter: ChannelFilter
  config: WeComConfig | FeishuConfig | WebhookConfig
  created_at: number
  updated_at: number
}

export interface ForwardLog {
  id: string
  message_id: string
  channel_id: string
  channel_name: string
  channel_type: string
  status: 'success' | 'failed'
  response: string
  created_at: number
}

export interface APIKey {
  id: string
  name: string
  key_prefix: string
  enabled: boolean
  last_used_at: number
  created_at: number
}

export interface SystemSettings {
  max_retained_messages: number
}
