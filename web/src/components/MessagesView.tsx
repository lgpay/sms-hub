import { useEffect, useMemo, useState, type FormEvent } from 'react'
import { api } from '../api'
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
  directionFilter: string
  slotFilter: number
  searchQuery: string
  loading: boolean
  onSelectDevice: (id: string) => void
  onChangeDirection: (dir: string) => void
  onChangeSlot: (slot: number) => void
  onChangeSearch: (q: string) => void
  onRefresh: () => void
  onMessageSent: (msg: Message) => void
}

export function MessagesView({
  devices,
  messages,
  totalMessages,
  selectedDeviceId,
  directionFilter,
  slotFilter,
  searchQuery,
  loading,
  onSelectDevice,
  onChangeDirection,
  onChangeSlot,
  onChangeSearch,
  onRefresh,
  onMessageSent,
}: Props) {
  const [viewMode, setViewMode] = useState<'timeline' | 'conversations'>('timeline')
  const [selectedAddress, setSelectedAddress] = useState<string>('')
  const [copiedId, setCopiedId] = useState<string>('')

  // Composer state
  const onlineDevices = useMemo(() => devices.filter((d) => d.online && d.enabled), [devices])
  const [sendDeviceId, setSendDeviceId] = useState<string>('')
  const [sendSlot, setSendSlot] = useState<number>(1)
  const [sendTo, setSendTo] = useState<string>('')
  const [sendText, setSendText] = useState<string>('')
  const [sending, setSending] = useState(false)
  const [sendFeedback, setSendFeedback] = useState<{
    type: 'info' | 'success' | 'error'
    text: string
  } | null>(null)

  const devicesById = useMemo(() => {
    const map = new Map<string, Device>()
    for (const d of devices) map.set(d.id, d)
    return map
  }, [devices])

  useEffect(() => {
    if (selectedDeviceId && devicesById.get(selectedDeviceId)?.online) {
      setSendDeviceId(selectedDeviceId)
      return
    }
    if (!sendDeviceId || !devicesById.get(sendDeviceId)?.online) {
      setSendDeviceId(onlineDevices[0]?.id ?? devices[0]?.id ?? '')
    }
  }, [selectedDeviceId, devices, onlineDevices, devicesById, sendDeviceId])

  const activeSendDevice = devicesById.get(sendDeviceId)

  useEffect(() => {
    if (!activeSendDevice?.sims?.length) return
    const hasSlot = activeSendDevice.sims.some((s) => s.slot === sendSlot)
    if (!hasSlot) {
      setSendSlot(activeSendDevice.sims[0].slot || 1)
    }
  }, [activeSendDevice, sendSlot])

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

  const handleQuickReply = (msg: Message) => {
    setSendTo(msg.address)
    if (devicesById.get(msg.device_id)?.online) {
      setSendDeviceId(msg.device_id)
    }
    if (msg.slot === 1 || msg.slot === 2) {
      setSendSlot(msg.slot)
    }
  }

  const handleSend = async (e: FormEvent) => {
    e.preventDefault()
    if (!sendDeviceId || !sendTo.trim() || !sendText.trim()) return
    setSending(true)
    setSendFeedback({ type: 'info', text: '发送中，正在等待手机回执...' })
    try {
      const res = await api.sendMessage({
        device_id: sendDeviceId,
        slot: sendSlot,
        to: sendTo.trim(),
        text: sendText,
      })
      onMessageSent(res.message)
      if (res.message.status === 'sent') {
        setSendFeedback({ type: 'success', text: `已发送至 ${res.message.address}` })
        setSendText('')
      } else if (res.message.status === 'pending') {
        setSendFeedback({
          type: 'info',
          text: '指令已下发，手机暂未在超时前返回结果（稍后自动更新状态）',
        })
      } else {
        setSendFeedback({
          type: 'error',
          text: `发送失败：${res.message.error_msg || '未知错误'}`,
        })
      }
    } catch (err) {
      setSendFeedback({
        type: 'error',
        text: err instanceof Error ? err.message : '发送失败',
      })
    } finally {
      setSending(false)
    }
  }

  const renderMessageCard = (m: Message) => {
    const otp = m.direction === 'in' ? extractVerificationCode(m.body) : null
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
            <span className="badge">{m.direction === 'in' ? '收信' : '发信'}</span>
            {m.direction === 'out' && (
              <span
                className={`badge ${
                  m.status === 'sent'
                    ? 'badge-success'
                    : m.status === 'failed'
                    ? 'badge-danger'
                    : 'badge-warning'
                }`}
              >
                {m.status === 'sent'
                  ? '已发送'
                  : m.status === 'failed'
                  ? `失败${m.error_msg ? `: ${m.error_msg}` : ''}`
                  : '发送中'}
              </span>
            )}
          </div>
          <span style={{ fontSize: 12, color: 'var(--text-muted)' }} title={formatFullTime(m.msg_time)}>
            {formatTime(m.msg_time)}
          </span>
        </div>

        <div className="msg-body">{m.body}</div>

        <div className="msg-actions">
          <div style={{ display: 'flex', gap: 8, alignItems: 'center' }}>
            {otp && (
              <button
                type="button"
                className="otp-btn"
                onClick={() => handleCopyOtp(m.id, otp)}
              >
                <span>验证码 {otp}</span>
                <span>{isCopied ? '✓ 已复制' : '复制'}</span>
              </button>
            )}
          </div>
          <button
            type="button"
            className="btn btn-sm"
            onClick={() => handleQuickReply(m)}
          >
            回复此号码
          </button>
        </div>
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
            <span>在线 {onlineDevices.length} 台</span>
            <span>· 汇总 {totalMessages} 条</span>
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
              <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
                <span className={`dot ${d.online ? 'online' : ''}`} />
                <span>{d.name}</span>
              </span>
              {d.battery_level >= 0 && (
                <span style={{ fontSize: 12, color: 'var(--text-muted)' }}>
                  {d.is_charging ? '⚡' : ''}
                  {d.battery_level}%
                </span>
              )}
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

      {/* Main Column: Remote Send + Filter Toolbar + Timeline / Conversation View */}
      <div>
        <div className="card composer-card">
          <div className="card-header" style={{ marginBottom: 10 }}>
            <h3 className="card-title">远程发短信</h3>
            {sendFeedback && (
              <span
                className={`badge ${
                  sendFeedback.type === 'success'
                    ? 'badge-success'
                    : sendFeedback.type === 'error'
                    ? 'badge-danger'
                    : 'badge-warning'
                }`}
              >
                {sendFeedback.text}
              </span>
            )}
          </div>
          <form onSubmit={handleSend}>
            <div className="composer-grid">
              <select
                className="select"
                value={sendDeviceId}
                onChange={(e) => setSendDeviceId(e.target.value)}
              >
                {devices.length === 0 && <option value="">暂无设备</option>}
                {devices.map((d) => (
                  <option key={d.id} value={d.id}>
                    {d.name} {d.online ? '(在线)' : '(离线)'}
                  </option>
                ))}
              </select>

              <select
                className="select"
                value={sendSlot}
                onChange={(e) => setSendSlot(Number(e.target.value))}
              >
                {activeSendDevice?.sims?.length ? (
                  activeSendDevice.sims.map((s) => (
                    <option key={s.slot} value={s.slot}>
                      {formatSimBadge(s)}
                    </option>
                  ))
                ) : (
                  <>
                    <option value={1}>SIM1</option>
                    <option value={2}>SIM2</option>
                  </>
                )}
              </select>

              <input
                className="input"
                placeholder="收件人号码 (如 10086)"
                value={sendTo}
                onChange={(e) => setSendTo(e.target.value)}
                required
              />
            </div>

            <div className="composer-bottom">
              <textarea
                className="textarea"
                rows={2}
                placeholder="输入短信内容（支持中文长短信自动分片）..."
                value={sendText}
                onChange={(e) => setSendText(e.target.value)}
                required
              />
              <button
                type="submit"
                className="btn btn-primary"
                style={{ height: 42, whiteSpace: 'nowrap' }}
                disabled={sending || !activeSendDevice?.online || !sendTo.trim() || !sendText.trim()}
              >
                {sending ? '发送中...' : '发送短信'}
              </button>
            </div>
          </form>
        </div>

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
              value={directionFilter}
              onChange={(e) => onChangeDirection(e.target.value)}
            >
              <option value="">全部方向</option>
              <option value="in">仅收信</option>
              <option value="out">仅发信</option>
            </select>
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
