import { useCallback, useEffect, useState } from 'react'
import { api, setUnauthorizedHandler } from './api'
import { ChannelsView } from './components/ChannelsView'
import { DevicesView } from './components/DevicesView'
import { LoginView } from './components/LoginView'
import { MessagesView } from './components/MessagesView'
import { SettingsView } from './components/SettingsView'
import type { APIKey, AdminUser, Channel, Device, ForwardLog, Message } from './types'

type Tab = 'messages' | 'devices' | 'channels' | 'settings'

export function App() {
  const [user, setUser] = useState<AdminUser | null>(null)
  const [authChecked, setAuthChecked] = useState(false)
  const [tab, setTab] = useState<Tab>('messages')
  const [sseConnected, setSseConnected] = useState(false)

  const [devices, setDevices] = useState<Device[]>([])
  const [messages, setMessages] = useState<Message[]>([])
  const [totalMessages, setTotalMessages] = useState(0)
  const [channels, setChannels] = useState<Channel[]>([])
  const [forwardLogs, setForwardLogs] = useState<ForwardLog[]>([])
  const [apiKeys, setApiKeys] = useState<APIKey[]>([])

  // Message filters
  const [selectedDeviceId, setSelectedDeviceId] = useState('')
  const [directionFilter, setDirectionFilter] = useState('')
  const [slotFilter, setSlotFilter] = useState(0)
  const [searchQuery, setSearchQuery] = useState('')
  const [loadingMessages, setLoadingMessages] = useState(false)

  useEffect(() => {
    setUnauthorizedHandler(() => {
      setUser(null)
    })
    api
      .me()
      .then((res) => setUser(res.user))
      .catch(() => setUser(null))
      .finally(() => setAuthChecked(true))
  }, [])

  const loadDevices = useCallback(async () => {
    const res = await api.listDevices()
    setDevices(res.items)
  }, [])

  const loadMessages = useCallback(async () => {
    setLoadingMessages(true)
    try {
      const res = await api.listMessages({
        device_id: selectedDeviceId || undefined,
        direction: directionFilter || undefined,
        slot: slotFilter || undefined,
        q: searchQuery.trim() || undefined,
        limit: 120,
      })
      setMessages(res.items)
      setTotalMessages(res.total)
    } finally {
      setLoadingMessages(false)
    }
  }, [selectedDeviceId, directionFilter, slotFilter, searchQuery])

  const loadChannelsAndLogs = useCallback(async () => {
    const [chRes, logRes] = await Promise.all([api.listChannels(), api.listForwardLogs('', 40)])
    setChannels(chRes.items)
    setForwardLogs(logRes.items)
  }, [])

  const loadApiKeys = useCallback(async () => {
    const res = await api.listAPIKeys()
    setApiKeys(res.items)
  }, [])

  useEffect(() => {
    if (!user) return
    void loadDevices()
    void loadChannelsAndLogs()
    void loadApiKeys()
  }, [user, loadDevices, loadChannelsAndLogs, loadApiKeys])

  useEffect(() => {
    if (!user) return
    const timer = setTimeout(() => {
      void loadMessages()
    }, 120)
    return () => clearTimeout(timer)
  }, [user, loadMessages])

  // Real-time SSE updates
  useEffect(() => {
    if (!user) {
      setSseConnected(false)
      return
    }
    const es = new EventSource('/api/admin/events')
    es.onopen = () => setSseConnected(true)
    es.onerror = () => setSseConnected(false)
    es.onmessage = (evt) => {
      try {
        const parsed = JSON.parse(evt.data) as { type: string }
        if (parsed.type === 'device.updated' || parsed.type === 'device.deleted') {
          void loadDevices()
        } else if (
          parsed.type === 'message.created' ||
          parsed.type === 'message.updated' ||
          parsed.type === 'messages.synced'
        ) {
          void loadMessages()
        } else if (parsed.type === 'forward.logged') {
          void api.listForwardLogs('', 40).then((r) => setForwardLogs(r.items))
        }
      } catch {
        // ignore keepalive comments or malformed chunks
      }
    }
    return () => {
      es.close()
      setSseConnected(false)
    }
  }, [user, loadDevices, loadMessages])

  const handleLogout = async () => {
    await api.logout().catch(() => {})
    setUser(null)
  }

  if (!authChecked) {
    return <div className="empty-state">加载中...</div>
  }

  if (!user) {
    return <LoginView onLogin={setUser} />
  }

  return (
    <div className="app-shell">
      <header className="topbar">
        <div className="brand">
          <div className="brand-badge">S</div>
          <span>sms-hub</span>
        </div>

        <nav className="nav-tabs">
          <button
            type="button"
            className={`nav-tab ${tab === 'messages' ? 'active' : ''}`}
            onClick={() => setTab('messages')}
          >
            短信收发
          </button>
          <button
            type="button"
            className={`nav-tab ${tab === 'devices' ? 'active' : ''}`}
            onClick={() => setTab('devices')}
          >
            设备管理 ({devices.filter((d) => d.online).length}/{devices.length})
          </button>
          <button
            type="button"
            className={`nav-tab ${tab === 'channels' ? 'active' : ''}`}
            onClick={() => setTab('channels')}
          >
            转发通道
          </button>
          <button
            type="button"
            className={`nav-tab ${tab === 'settings' ? 'active' : ''}`}
            onClick={() => setTab('settings')}
          >
            API 与设置
          </button>
        </nav>

        <div className="topbar-right">
          <span className="sse-pill" title="实时事件连接状态">
            <span className={`dot ${sseConnected ? 'online' : ''}`} />
            <span>{sseConnected ? '实时同步' : '重连中'}</span>
          </span>
          <span style={{ fontSize: 13, color: 'var(--text-muted)' }}>{user.username}</span>
          <button type="button" className="btn btn-sm" onClick={handleLogout}>
            退出
          </button>
        </div>
      </header>

      <main className="main-container">
        {tab === 'messages' && (
          <MessagesView
            devices={devices}
            messages={messages}
            totalMessages={totalMessages}
            selectedDeviceId={selectedDeviceId}
            directionFilter={directionFilter}
            slotFilter={slotFilter}
            searchQuery={searchQuery}
            loading={loadingMessages}
            onSelectDevice={setSelectedDeviceId}
            onChangeDirection={setDirectionFilter}
            onChangeSlot={setSlotFilter}
            onChangeSearch={setSearchQuery}
            onRefresh={() => {
              void loadDevices()
              void loadMessages()
            }}
            onMessageSent={() => void loadMessages()}
          />
        )}

        {tab === 'devices' && <DevicesView devices={devices} onChanged={() => void loadDevices()} />}

        {tab === 'channels' && (
          <ChannelsView
            devices={devices}
            channels={channels}
            logs={forwardLogs}
            onChanged={() => void loadChannelsAndLogs()}
          />
        )}

        {tab === 'settings' && (
          <SettingsView apiKeys={apiKeys} onChanged={() => void loadApiKeys()} />
        )}
      </main>
    </div>
  )
}
