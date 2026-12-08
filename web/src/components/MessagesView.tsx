import { useEffect, useMemo, useState } from 'react'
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
  slotFilter: number
  searchQuery: string
  loading: boolean
  onSelectDevice: (id: string) => void
  onChangeSlot: (slot: number) => void
  onChangeSearch: (q: string) => void
  onRefresh: () => void
  onGoDevices?: () => void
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
  onGoDevices,
}: Props) {
  const [viewMode, setViewMode] = useState<'timeline' | 'conversations'>('timeline')
  const [selectedAddress, setSelectedAddress] = useState<string>('')
  const [copiedId, setCopiedId] = useState<string>('')
  const [selectedIds, setSelectedIds] = useState<Set<string>>(() => new Set())
  const [deleting, setDeleting] = useState(false)
  const [deleteError, setDeleteError] = useState('')

  useEffect(() => {
    const valid = new Set(messages.map((m) => m.id))
    setSelectedIds((prev) => {
      if (prev.size === 0) return prev
      const next = new Set<string>()
      for (const id of prev) {
        if (valid.has(id)) next.add(id)
      }
      return next.size === prev.size ? prev : next
    })
  }, [messages])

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

  const toggleSelect = (id: string) => {
    setSelectedIds((prev) => {
      const next = new Set(prev)
      if (next.has(id)) {
        next.delete(id)
      } else {
        next.add(id)
      }
      return next
    })
  }

  const handleDeleteSingle = async (m: Message) => {
    if (!window.confirm(`确定删除来自「${m.address || '未知号码'}」的这条短信？`)) return
    setDeleting(true)
    setDeleteError('')
    try {
      await api.deleteMessage(m.id)
      setSelectedIds((prev) => {
        if (!prev.has(m.id)) return prev
        const next = new Set(prev)
        next.delete(m.id)
        return next
      })
      onRefresh()
    } catch (err) {
      setDeleteError(err instanceof Error ? err.message : '删除短信失败')
    } finally {
      setDeleting(false)
    }
  }

  const renderMessageCard = (m: Message) => {
    const otp = extractVerificationCode(m.body)
    const devName = m.device_name || devicesById.get(m.device_id)?.name || m.device_id
    const simLabel = formatMessageSim(m, devicesById)
    const isCopied = otp && copiedId === `${m.id}:${otp}`
    const checked = selectedIds.has(m.id)

    return (
      <div
        key={m.id}
        className={`msg-item ${m.direction}`}
        style={
          checked
            ? { borderColor: 'var(--primary)', background: '#f8faff' }
            : undefined
        }
      >
        <div className="msg-head">
          <div className="msg-meta">
            <input
              type="checkbox"
              checked={checked}
              disabled={deleting}
              aria-label={`选择短信 ${m.address || m.id}`}
              onChange={() => toggleSelect(m.id)}
              style={{ cursor: 'pointer' }}
            />
            <span className="msg-address">{m.address || '未知号码'}</span>
            <span className="badge badge-primary">
              {devName} · {simLabel}
            </span>
          </div>
          <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
            <span style={{ fontSize: 12, color: 'var(--text-muted)' }} title={formatFullTime(m.msg_time)}>
              {formatTime(m.msg_time)}
            </span>
            <button
              type="button"
              className="btn btn-sm btn-ghost-danger"
              disabled={deleting}
              onClick={() => handleDeleteSingle(m)}
            >
              删除
            </button>
          </div>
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
  const visibleMessages =
    viewMode === 'timeline' ? messages : activeConversation?.thread ?? []
  const allVisibleSelected =
    visibleMessages.length > 0 && visibleMessages.every((m) => selectedIds.has(m.id))
  const selectedCount = selectedIds.size

  const handleToggleSelectAllVisible = () => {
    setSelectedIds((prev) => {
      const next = new Set(prev)
      if (allVisibleSelected) {
        for (const m of visibleMessages) next.delete(m.id)
      } else {
        for (const m of visibleMessages) next.add(m.id)
      }
      return next
    })
  }

  const handleBatchDelete = async () => {
    if (selectedCount === 0) return
    if (!window.confirm(`确定删除已选中的 ${selectedCount} 条短信？此操作不可恢复。`)) return
    setDeleting(true)
    setDeleteError('')
    try {
      await api.batchDeleteMessages(Array.from(selectedIds))
      setSelectedIds(new Set())
      onRefresh()
    } catch (err) {
      setDeleteError(err instanceof Error ? err.message : '批量删除失败')
    } finally {
      setDeleting(false)
    }
  }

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
                <span>待同步卡槽信息</span>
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

          {deleteError && <div className="alert alert-error">{deleteError}</div>}

          {visibleMessages.length > 0 && (
            <div
              style={{
                display: 'flex',
                alignItems: 'center',
                justifyContent: 'space-between',
                gap: 10,
                flexWrap: 'wrap',
                padding: '8px 12px',
                marginBottom: 12,
                background: '#f8fafc',
                border: '1px solid var(--border)',
                borderRadius: 8,
                fontSize: 13,
              }}
            >
              <label style={{ display: 'flex', alignItems: 'center', gap: 8, cursor: 'pointer' }}>
                <input
                  type="checkbox"
                  checked={allVisibleSelected}
                  disabled={deleting}
                  onChange={handleToggleSelectAllVisible}
                />
                <span>全选当前 ({visibleMessages.length})</span>
              </label>

              <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                {selectedCount > 0 ? (
                  <>
                    <span style={{ color: 'var(--text-muted)' }}>已选 {selectedCount} 条</span>
                    <button
                      type="button"
                      className="btn btn-sm"
                      disabled={deleting}
                      onClick={() => setSelectedIds(new Set())}
                    >
                      取消选择
                    </button>
                    <button
                      type="button"
                      className="btn btn-sm btn-danger"
                      disabled={deleting}
                      onClick={handleBatchDelete}
                    >
                      {deleting ? '删除中...' : `删除所选 (${selectedCount})`}
                    </button>
                  </>
                ) : (
                  <span style={{ color: 'var(--text-muted)', fontSize: 12 }}>勾选短信可批量删除</span>
                )}
              </div>
            </div>
          )}

          {messages.length === 0 ? (
            devices.length === 0 && !searchQuery && slotFilter === 0 ? (
              <div className="empty-state">
                <div style={{ fontWeight: 600, color: 'var(--text)', marginBottom: 6 }}>
                  尚未接入任何设备
                </div>
                <div style={{ fontSize: 13, marginBottom: 14 }}>
                  添加手机设备并完成扫码配对后，收到的短信将自动汇总至此
                </div>
                {onGoDevices && (
                  <button type="button" className="btn btn-primary" onClick={onGoDevices}>
                    立即添加设备
                  </button>
                )}
              </div>
            ) : (
              <div className="empty-state">暂无匹配的短信记录</div>
            )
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
