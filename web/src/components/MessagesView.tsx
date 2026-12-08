import { useEffect, useMemo, useState } from 'react'
import type { Device, Message } from '../types'
import {
  copyToClipboard,
  extractVerificationCode,
  formatFullTime,
  formatMessageSim,
  formatSimBadge,
  formatTime,
} from '../utils/otp'

interface Props {
  devices: Device[]
  messages: Message[]
  totalMessages: number
  selectedDeviceId: string
  slotFilter: number
  searchQuery: string
  loading: boolean
  onSelectDevice: (id: string) => void
  onChangeSlot: (slot: number) => void
  onChangeSearch: (q: string) => void
  onRefresh: () => void
}

export function MessagesView({
  devices,
  messages,
  totalMessages,
  selectedDeviceId,
  slotFilter,
  searchQuery,
  loading,
  onSelectDevice,
  onChangeSlot,
  onChangeSearch,
  onRefresh,
}: Props) {
  const [viewMode, setViewMode] = useState<'timeline' | 'conversations'>('timeline')
  const [selectedAddress, setSelectedAddress] = useState<string>('')
  const [copiedId, setCopiedId] = useState<string>('')

  const devicesById = useMemo(() => {
    const map = new Map<string, Device>()
    for (const d of devices) map.set(d.id, d)
    return map
  }, [devices])

  const conversations = useMemo(() => {
    const groups = new Map<string, Message[]>()
    for (const m of messages) {
      const key = m.address || '未知号码'
      const arr = groups.get(key)
      if (arr) {
        arr.push(m)
      } else {
        groups.set(key, [m])
      }
    }
    return Array.from(groups.entries()).map(([address, list]) => {
      const sorted = [...list].sort((a, b) => b.msg_time - a.msg_time)
      return {
        address,
        latest: sorted[0],
        count: sorted.length,
        thread: [...sorted].reverse(),
      }
    })
  }, [messages])

  useEffect(() => {
    if (viewMode === 'conversations') {
      if (!selectedAddress || !conversations.some((c) => c.address === selectedAddress)) {
        setSelectedAddress(conversations[0]?.address ?? '')
      }
    }
  }, [viewMode, conversations, selectedAddress])

  const handleCopyOtp = async (msgId: string, code: string) => {
    const ok = await copyToClipboard(code)
    if (ok) {
      setCopiedId(`${msgId}:${code}`)
      setTimeout(() => setCopiedId(''), 1800)
    }
  }

  const renderMessageCard = (m: Message) => {
    const otp = extractVerificationCode(m.body)
    const devName = m.device_name || devicesById.get(m.device_id)?.name || m.device_id
    const simLabel = formatMessageSim(m, devicesById)
    const isCopied = otp && copiedId === `${m.id}:${otp}`

    return (
      <div key={m.id} className={`msg-item ${m.direction}`}>
        <div className="msg-head">
          <div className="msg-meta">
            <span className="msg-address">{m.address || '未知号码'}</span>
            <span className="badge badge-primary">
              {devName} · {simLabel}
            </span>
          </div>
          <span style={{ fontSize: 12, color: 'var(--text-muted)' }} title={formatFullTime(m.msg_time)}>
            {formatTime(m.msg_time)}
          </span>
        </div>

        <div className="msg-body">{m.body}</div>

        {otp && (
          <div className="msg-actions">
            <button
              type="button"
              className="otp-btn"
              onClick={() => handleCopyOtp(m.id, otp)}
            >
              <span>验证码 {otp}</span>
              <span>{isCopied ? '✓ 已复制' : '复制'}</span>
            </button>
          </div>
        )}
      </div>
    )
  }

  const activeConversation = conversations.find((c) => c.address === selectedAddress)

  return (
    <div className="inbox-layout">
      {/* Left Device Filter Sidebar */}
      <aside className="device-sidebar">
        <button
          type="button"
          className={`device-pill ${selectedDeviceId === '' ? 'active' : ''}`}
          onClick={() => onSelectDevice('')}
        >
          <div className="device-pill-top">
            <span>全部设备</span>
            <span className="badge">{devices.length} 台</span>
          </div>
          <div className="device-pill-meta">
            <span>汇总 {totalMessages} 条短信</span>
          </div>
        </button>

        {devices.map((d) => (
          <button
            key={d.id}
            type="button"
            className={`device-pill ${selectedDeviceId === d.id ? 'active' : ''}`}
            onClick={() => onSelectDevice(d.id)}
          >
            <div className="device-pill-top">
              <span>{d.name}</span>
              {!d.enabled && <span className="badge badge-danger">已禁用</span>}
            </div>
            <div className="device-pill-meta">
              {d.sims?.length ? (
                d.sims.map((sim) => (
                  <span key={sim.slot} className="sim-tag">
                    {formatSimBadge(sim)}
                  </span>
                ))
              ) : (
                <span>暂未上报 SIM 信息</span>
              )}
            </div>
          </button>
        ))}
      </aside>

      {/* Main Column: Filter Toolbar + Timeline / Conversation View */}
      <div>
        <div className="card">
          <div className="toolbar">
            <input
              className="input toolbar-search"
              placeholder="搜索号码或短信内容..."
              value={searchQuery}
              onChange={(e) => onChangeSearch(e.target.value)}
            />
            <select
              className="select"
              style={{ width: 'auto' }}
              value={slotFilter}
              onChange={(e) => onChangeSlot(Number(e.target.value))}
            >
              <option value={0}>全部卡槽</option>
              <option value={1}>SIM1</option>
              <option value={2}>SIM2</option>
            </select>
            <div className="segmented">
              <button
                type="button"
                className={viewMode === 'timeline' ? 'active' : ''}
                onClick={() => setViewMode('timeline')}
              >
                时间线
              </button>
              <button
                type="button"
                className={viewMode === 'conversations' ? 'active' : ''}
                onClick={() => setViewMode('conversations')}
              >
                会话视图
              </button>
            </div>
            <button type="button" className="btn" onClick={onRefresh} disabled={loading}>
              {loading ? '刷新中' : '刷新'}
            </button>
          </div>

          {messages.length === 0 ? (
            <div className="empty-state">暂无匹配的短信记录</div>
          ) : viewMode === 'timeline' ? (
            <div className="msg-list">{messages.map(renderMessageCard)}</div>
          ) : (
            <div className="conv-grid">
              <div className="conv-list">
                {conversations.map((c) => (
                  <button
                    key={c.address}
                    type="button"
                    className={`conv-item ${selectedAddress === c.address ? 'active' : ''}`}
                    onClick={() => setSelectedAddress(c.address)}
                  >
                    <div style={{ display: 'flex', justifyContent: 'space-between', gap: 6 }}>
                      <strong style={{ fontSize: 13 }}>{c.address}</strong>
                      <span className="badge">{c.count}</span>
                    </div>
                    <div className="conv-preview">{c.latest.body}</div>
                    <div style={{ fontSize: 11, color: 'var(--text-muted)', marginTop: 2 }}>
                      {formatTime(c.latest.msg_time)}
                    </div>
                  </button>
                ))}
              </div>
              <div className="msg-list">
                {activeConversation ? (
                  activeConversation.thread.map(renderMessageCard)
                ) : (
                  <div className="empty-state">请选择左侧号码会话</div>
                )}
              </div>
            </div>
          )}
        </div>
      </div>
    </div>
  )
}
