import { useEffect, useState, type FormEvent } from 'react'
import { api } from '../api'
import type { APIKey } from '../types'
import { copyToClipboard, formatFullTime } from '../utils/otp'

interface Props {
  apiKeys: APIKey[]
  onChanged: () => void
}

const RETENTION_PRESETS = [
  { label: '50 条', value: 50 },
  { label: '100 条（默认）', value: 100 },
  { label: '500 条', value: 500 },
  { label: '1000 条', value: 1000 },
  { label: '不限制 (0)', value: 0 },
]

export function SettingsView({ apiKeys, onChanged }: Props) {
  const [maxRetainedInput, setMaxRetainedInput] = useState('100')
  const [savingRetention, setSavingRetention] = useState(false)

  const [newKeyName, setNewKeyName] = useState('')
  const [createdKeyModal, setCreatedKeyModal] = useState<{ name: string; key: string } | null>(
    null
  )
  const [copiedKey, setCopiedKey] = useState(false)

  const [currentPassword, setCurrentPassword] = useState('')
  const [newPassword, setNewPassword] = useState('')
  const [notice, setNotice] = useState('')
  const [error, setError] = useState('')

  const origin = window.location.origin

  useEffect(() => {
    api
      .getSettings()
      .then((res) => setMaxRetainedInput(String(res.max_retained_messages)))
      .catch(() => {})
  }, [])

  const handleSaveRetention = async (e: FormEvent) => {
    e.preventDefault()
    const parsed = Number(maxRetainedInput.trim())
    if (!Number.isInteger(parsed) || parsed < 0 || parsed > 100000) {
      setError('保留短信条数必须是 0 到 100000 之间的整数（0 表示不限制）')
      return
    }
    setSavingRetention(true)
    setError('')
    setNotice('')
    try {
      const res = await api.updateSettings({ max_retained_messages: parsed })
      setMaxRetainedInput(String(res.max_retained_messages))
      const baseMsg =
        res.max_retained_messages === 0
          ? '已保存短信保留策略：不限制保留条数'
          : `已保存短信保留策略：最多保留最新 ${res.max_retained_messages} 条`
      setNotice(res.pruned > 0 ? `${baseMsg}（本次已清理 ${res.pruned} 条旧短信）` : baseMsg)
      onChanged()
    } catch (err) {
      setError(err instanceof Error ? err.message : '保存保留配置失败')
    } finally {
      setSavingRetention(false)
    }
  }

  const handleCreateKey = async (e: FormEvent) => {
    e.preventDefault()
    if (!newKeyName.trim()) return
    setError('')
    try {
      const res = await api.createAPIKey(newKeyName.trim())
      setNewKeyName('')
      setCreatedKeyModal({ name: res.api_key.name, key: res.key })
      setCopiedKey(false)
      onChanged()
    } catch (err) {
      setError(err instanceof Error ? err.message : '创建 API Key 失败')
    }
  }

  const handleToggleKey = async (k: APIKey) => {
    setError('')
    try {
      await api.updateAPIKey(k.id, { enabled: !k.enabled })
      onChanged()
    } catch (err) {
      setError(err instanceof Error ? err.message : '操作失败')
    }
  }

  const handleDeleteKey = async (k: APIKey) => {
    if (!window.confirm(`确定吊销 API Key「${k.name}」？`)) return
    setError('')
    try {
      await api.deleteAPIKey(k.id)
      onChanged()
    } catch (err) {
      setError(err instanceof Error ? err.message : '删除失败')
    }
  }

  const handleChangePassword = async (e: FormEvent) => {
    e.preventDefault()
    setError('')
    setNotice('')
    try {
      await api.changePassword(currentPassword, newPassword)
      setCurrentPassword('')
      setNewPassword('')
      setNotice('管理员密码修改成功（其余登录会话已自动失效）')
    } catch (err) {
      setError(err instanceof Error ? err.message : '修改密码失败')
    }
  }

  return (
    <div>
      {error && <div className="alert alert-error">{error}</div>}
      {notice && <div className="alert alert-success">{notice}</div>}

      <div className="card" style={{ marginBottom: 16 }}>
        <div className="card-header">
          <h3 className="card-title">短信保留策略</h3>
        </div>
        <form onSubmit={handleSaveRetention}>
          <div
            style={{
              display: 'flex',
              alignItems: 'center',
              gap: 10,
              flexWrap: 'wrap',
              marginBottom: 10,
            }}
          >
            <label className="form-label" style={{ marginBottom: 0 }}>
              保留最新短信条数：
            </label>
            <input
              className="input"
              type="number"
              min={0}
              max={100000}
              style={{ width: 130 }}
              value={maxRetainedInput}
              onChange={(e) => setMaxRetainedInput(e.target.value)}
              required
            />
            <button type="submit" className="btn btn-primary" disabled={savingRetention}>
              {savingRetention ? '保存中...' : '保存保留配置'}
            </button>
          </div>
          <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap', marginBottom: 8 }}>
            {RETENTION_PRESETS.map((p) => (
              <button
                key={p.value}
                type="button"
                className="btn btn-sm"
                onClick={() => setMaxRetainedInput(String(p.value))}
              >
                {p.label}
              </button>
            ))}
          </div>
          <div style={{ fontSize: 12, color: 'var(--text-muted)' }}>
            默认仅保存最新 100 条短信；收到新短信或同步时自动清理超出条数的旧记录（设为 0 表示不限制）。
          </div>
        </form>
      </div>

      <div className="grid-2" style={{ marginBottom: 16 }}>
        <div className="card">
          <div className="card-header">
            <h3 className="card-title">对外接口密钥（API Key）</h3>
          </div>
          <form
            onSubmit={handleCreateKey}
            style={{ display: 'flex', gap: 8, marginBottom: 14, flexWrap: 'wrap' }}
          >
            <input
              className="input"
              style={{ flex: 1, minWidth: 180 }}
              placeholder="输入用途说明（如：内部系统对接 / 自动化脚本）"
              value={newKeyName}
              onChange={(e) => setNewKeyName(e.target.value)}
              required
            />
            <button type="submit" className="btn btn-primary">
              + 生成 API Key
            </button>
          </form>

          {apiKeys.length === 0 ? (
            <div className="empty-state">暂无对外 API Key</div>
          ) : (
            <div className="table-wrap">
              <table className="responsive-table">
                <thead>
                  <tr>
                    <th>名称 / 前缀</th>
                    <th>状态</th>
                    <th>最近使用</th>
                    <th>操作</th>
                  </tr>
                </thead>
                <tbody>
                  {apiKeys.map((k) => (
                    <tr key={k.id}>
                      <td data-label="名称 / 前缀">
                        <div>
                          <strong>{k.name}</strong>
                        </div>
                        <div style={{ fontSize: 12, color: 'var(--text-muted)' }}>
                          {k.key_prefix}...
                        </div>
                      </td>
                      <td data-label="状态">
                        <span className={`badge ${k.enabled ? 'badge-success' : ''}`}>
                          {k.enabled ? '启用' : '禁用'}
                        </span>
                      </td>
                      <td data-label="最近使用" style={{ fontSize: 12, color: 'var(--text-muted)' }}>
                        {formatFullTime(k.last_used_at)}
                      </td>
                      <td className="td-actions">
                        <div style={{ display: 'flex', gap: 6 }}>
                          <button
                            type="button"
                            className="btn btn-sm"
                            onClick={() => handleToggleKey(k)}
                          >
                            {k.enabled ? '禁用' : '启用'}
                          </button>
                          <button
                            type="button"
                            className="btn btn-sm btn-danger"
                            onClick={() => handleDeleteKey(k)}
                          >
                            吊销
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

        <div className="card">
          <div className="card-header">
            <h3 className="card-title">管理员密码</h3>
          </div>
          <form onSubmit={handleChangePassword}>
            <div className="form-field">
              <label className="form-label">当前密码</label>
              <input
                className="input"
                type="password"
                value={currentPassword}
                onChange={(e) => setCurrentPassword(e.target.value)}
                required
              />
            </div>
            <div className="form-field">
              <label className="form-label">新密码（至少 8 位）</label>
              <input
                className="input"
                type="password"
                minLength={8}
                value={newPassword}
                onChange={(e) => setNewPassword(e.target.value)}
                required
              />
            </div>
            <button type="submit" className="btn btn-primary">
              更新管理员密码
            </button>
          </form>
        </div>
      </div>

      <div className="card">
        <div className="card-header">
          <h3 className="card-title">接口调用示例（/api/v1/*）</h3>
        </div>
        <div className="code-box">{`# 1. 查询设备列表
curl -H "Authorization: Bearer <API_KEY>" "${origin}/api/v1/devices"

# 2. 查询最新短信
curl -H "Authorization: Bearer <API_KEY>" "${origin}/api/v1/messages?limit=20"

# 3. 查看已配置转发通道
curl -H "Authorization: Bearer <API_KEY>" "${origin}/api/v1/channels"`}</div>
      </div>

      {createdKeyModal && (
        <div className="modal-backdrop">
          <div className="modal">
            <h3 style={{ marginTop: 0 }}>API Key 已生成（仅展示一次）</h3>
            <p style={{ fontSize: 13, color: 'var(--text-muted)' }}>
              用途：{createdKeyModal.name}。请立即复制保存，关闭窗口后将仅显示前缀。
            </p>
            <div className="code-box" style={{ marginBottom: 14 }}>
              {createdKeyModal.key}
            </div>
            <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
              <button
                type="button"
                className="btn btn-primary"
                onClick={async () => {
                  const ok = await copyToClipboard(createdKeyModal.key)
                  if (ok) setCopiedKey(true)
                }}
              >
                {copiedKey ? '✓ 已复制' : '一键复制'}
              </button>
              <button type="button" className="btn" onClick={() => setCreatedKeyModal(null)}>
                关闭
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  )
}
