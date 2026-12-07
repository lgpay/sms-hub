import { useState, type FormEvent } from 'react'
import { api } from '../api'
import type { Device } from '../types'
import { copyToClipboard, formatFullTime, formatSimBadge } from '../utils/otp'

interface Props {
  devices: Device[]
  onChanged: () => void
}

export function DevicesView({ devices, onChanged }: Props) {
  const [newName, setNewName] = useState('')
  const [creating, setCreating] = useState(false)
  const [tokenModal, setTokenModal] = useState<{ name: string; token: string } | null>(null)
  const [copiedToken, setCopiedToken] = useState(false)

  const [editing, setEditing] = useState<Device | null>(null)
  const [editName, setEditName] = useState('')
  const [editEnabled, setEditEnabled] = useState(true)
  const [sim1Alias, setSim1Alias] = useState('')
  const [sim2Alias, setSim2Alias] = useState('')

  const [notice, setNotice] = useState('')
  const [error, setError] = useState('')

  const handleCreate = async (e: FormEvent) => {
    e.preventDefault()
    if (!newName.trim()) return
    setCreating(true)
    setError('')
    try {
      const res = await api.createDevice(newName.trim())
      setNewName('')
      setTokenModal({ name: res.device.name, token: res.token })
      setCopiedToken(false)
      onChanged()
    } catch (err) {
      setError(err instanceof Error ? err.message : '创建失败')
    } finally {
      setCreating(false)
    }
  }

  const openEdit = (d: Device) => {
    setEditing(d)
    setEditName(d.name)
    setEditEnabled(d.enabled)
    setSim1Alias(d.sims.find((s) => s.slot === 1)?.alias || '')
    setSim2Alias(d.sims.find((s) => s.slot === 2)?.alias || '')
  }

  const handleSaveEdit = async (e: FormEvent) => {
    e.preventDefault()
    if (!editing) return
    setError('')
    try {
      await api.updateDevice(editing.id, {
        name: editName.trim(),
        enabled: editEnabled,
        sim_aliases: { 1: sim1Alias.trim(), 2: sim2Alias.trim() },
      })
      setEditing(null)
      setNotice('设备配置已更新')
      onChanged()
    } catch (err) {
      setError(err instanceof Error ? err.message : '保存失败')
    }
  }

  const handleResetToken = async (d: Device) => {
    if (!window.confirm(`确定重置设备「${d.name}」的 Token？旧 Token 将立即断开失效。`)) return
    setError('')
    try {
      const res = await api.resetDeviceToken(d.id)
      setTokenModal({ name: d.name, token: res.token })
      setCopiedToken(false)
      onChanged()
    } catch (err) {
      setError(err instanceof Error ? err.message : '重置失败')
    }
  }

  const handleSync = async (d: Device) => {
    setError('')
    setNotice('')
    try {
      await api.syncDevice(d.id, 100, 'all')
      setNotice(`已向「${d.name}」下发同步最近 100 条历史短信指令`)
    } catch (err) {
      setError(err instanceof Error ? err.message : '下发同步失败')
    }
  }

  const handleDelete = async (d: Device) => {
    if (!window.confirm(`确定删除设备「${d.name}」及其全部短信记录？此操作不可恢复。`)) return
    setError('')
    try {
      await api.deleteDevice(d.id)
      setNotice(`已删除设备「${d.name}」`)
      onChanged()
    } catch (err) {
      setError(err instanceof Error ? err.message : '删除失败')
    }
  }

  return (
    <div>
      {error && <div className="alert alert-error">{error}</div>}
      {notice && <div className="alert alert-success">{notice}</div>}

      <div className="card" style={{ marginBottom: 16 }}>
        <div className="card-header">
          <h3 className="card-title">新增手机设备</h3>
        </div>
        <form onSubmit={handleCreate} style={{ display: 'flex', gap: 10, flexWrap: 'wrap' }}>
          <input
            className="input"
            style={{ maxWidth: 320 }}
            placeholder="设备名称（如：小米9 双卡主力机）"
            value={newName}
            onChange={(e) => setNewName(e.target.value)}
            required
          />
          <button type="submit" className="btn btn-primary" disabled={creating}>
            {creating ? '创建中...' : '+ 新增设备并生成 Token'}
          </button>
        </form>
      </div>

      <div className="card">
        <div className="card-header">
          <h3 className="card-title">已接入设备 ({devices.length})</h3>
        </div>

        {devices.length === 0 ? (
          <div className="empty-state">尚未添加任何设备，请先在上方新增设备获取 Token</div>
        ) : (
          <div className="table-wrap">
            <table>
              <thead>
                <tr>
                  <th>设备名称</th>
                  <th>状态 / 系统</th>
                  <th>电量</th>
                  <th>双卡识别与别名</th>
                  <th>最近心跳</th>
                  <th>操作</th>
                </tr>
              </thead>
              <tbody>
                {devices.map((d) => (
                  <tr key={d.id}>
                    <td>
                      <div style={{ fontWeight: 600 }}>{d.name}</div>
                      <div style={{ fontSize: 12, color: 'var(--text-muted)' }}>ID: {d.id}</div>
                    </td>
                    <td>
                      <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
                        <span className={`badge ${d.online ? 'badge-success' : ''}`}>
                          <span className={`dot ${d.online ? 'online' : ''}`} />
                          {d.online ? '在线' : '离线'}
                        </span>
                        {!d.enabled && <span className="badge badge-danger">已禁用</span>}
                      </div>
                      <div style={{ fontSize: 12, color: 'var(--text-muted)', marginTop: 4 }}>
                        {d.model || '-'} {d.android_version ? `· Android ${d.android_version}` : ''}{' '}
                        {d.app_version ? `· v${d.app_version}` : ''}
                      </div>
                    </td>
                    <td>
                      {d.battery_level >= 0 ? (
                        <span>
                          {d.is_charging ? '⚡ ' : ''}
                          {d.battery_level}%
                        </span>
                      ) : (
                        '-'
                      )}
                    </td>
                    <td>
                      <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                        {d.sims?.length ? (
                          d.sims.map((s) => (
                            <span key={s.slot} className="sim-tag">
                              {formatSimBadge(s)}
                              {s.alias && s.carrier ? ` (${s.carrier})` : ''}
                            </span>
                          ))
                        ) : (
                          <span style={{ color: 'var(--text-muted)' }}>等待上报</span>
                        )}
                      </div>
                    </td>
                    <td style={{ fontSize: 12, color: 'var(--text-muted)' }}>
                      {formatFullTime(d.last_seen_at)}
                    </td>
                    <td>
                      <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
                        <button type="button" className="btn btn-sm" onClick={() => openEdit(d)}>
                          编辑/别名
                        </button>
                        <button
                          type="button"
                          className="btn btn-sm"
                          disabled={!d.online}
                          onClick={() => handleSync(d)}
                        >
                          同步历史短信
                        </button>
                        <button
                          type="button"
                          className="btn btn-sm"
                          onClick={() => handleResetToken(d)}
                        >
                          重置 Token
                        </button>
                        <button
                          type="button"
                          className="btn btn-sm btn-danger"
                          onClick={() => handleDelete(d)}
                        >
                          删除
                        </button>
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>

      {/* One-time Token Modal */}
      {tokenModal && (
        <div className="modal-backdrop">
          <div className="modal">
            <h3 style={{ marginTop: 0 }}>设备接入 Token（仅展示一次）</h3>
            <p style={{ color: 'var(--text-muted)', fontSize: 13 }}>
              请将以下 Token 填入手机端 sms-hub App 的「Device Token」输入框，关闭窗口后将无法再次查看明文。
            </p>
            <div style={{ marginBottom: 8, fontWeight: 600 }}>设备：{tokenModal.name}</div>
            <div className="code-box" style={{ marginBottom: 12 }}>
              {tokenModal.token}
            </div>
            <div style={{ marginBottom: 14, fontSize: 12, color: 'var(--text-muted)' }}>
              服务器地址请填写当前站点地址（例如：{window.location.origin}）
            </div>
            <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
              <button
                type="button"
                className="btn btn-primary"
                onClick={async () => {
                  const ok = await copyToClipboard(tokenModal.token)
                  if (ok) setCopiedToken(true)
                }}
              >
                {copiedToken ? '✓ 已复制 Token' : '一键复制 Token'}
              </button>
              <button type="button" className="btn" onClick={() => setTokenModal(null)}>
                我已保存，关闭
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Edit Device Modal */}
      {editing && (
        <div className="modal-backdrop">
          <div className="modal">
            <h3 style={{ marginTop: 0 }}>编辑设备与卡槽别名</h3>
            <form onSubmit={handleSaveEdit}>
              <div className="form-field">
                <label className="form-label">设备名称</label>
                <input
                  className="input"
                  value={editName}
                  onChange={(e) => setEditName(e.target.value)}
                  required
                />
              </div>
              <div className="form-field">
                <label className="form-label">SIM1 自定义别名</label>
                <input
                  className="input"
                  placeholder="例如：主号电信（留空显示运营商名称）"
                  value={sim1Alias}
                  onChange={(e) => setSim1Alias(e.target.value)}
                />
              </div>
              <div className="form-field">
                <label className="form-label">SIM2 自定义别名</label>
                <input
                  className="input"
                  placeholder="例如：香港副卡 CMHK"
                  value={sim2Alias}
                  onChange={(e) => setSim2Alias(e.target.value)}
                />
              </div>
              <div className="form-field">
                <label style={{ display: 'flex', alignItems: 'center', gap: 8, cursor: 'pointer' }}>
                  <input
                    type="checkbox"
                    checked={editEnabled}
                    onChange={(e) => setEditEnabled(e.target.checked)}
                  />
                  <span>允许此设备连接（取消勾选会立即断开长连接）</span>
                </label>
              </div>
              <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
                <button type="button" className="btn" onClick={() => setEditing(null)}>
                  取消
                </button>
                <button type="submit" className="btn btn-primary">
                  保存
                </button>
              </div>
            </form>
          </div>
        </div>
      )}
    </div>
  )
}
