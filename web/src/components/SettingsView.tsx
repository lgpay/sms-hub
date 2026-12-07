import { useState, type FormEvent } from 'react'
import { api } from '../api'
import type { APIKey } from '../types'
import { copyToClipboard, formatFullTime } from '../utils/otp'

interface Props {
  apiKeys: APIKey[]
  onChanged: () => void
}

export function SettingsView({ apiKeys, onChanged }: Props) {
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

      <div className="grid-2" style={{ marginBottom: 16 }}>
        <div className="card">
          <div className="card-header">
            <h3 className="card-title">对外 API Key 管理</h3>
          </div>
          <form
            onSubmit={handleCreateKey}
            style={{ display: 'flex', gap: 8, marginBottom: 14, flexWrap: 'wrap' }}
          >
            <input
              className="input"
              style={{ flex: 1, minWidth: 180 }}
              placeholder="Key 用途备注（如：n8n / 脚本）"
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
              <table>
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
                      <td>
                        <div>
                          <strong>{k.name}</strong>
                        </div>
                        <div style={{ fontSize: 12, color: 'var(--text-muted)' }}>
                          {k.key_prefix}...
                        </div>
                      </td>
                      <td>
                        <span className={`badge ${k.enabled ? 'badge-success' : ''}`}>
                          {k.enabled ? '启用' : '禁用'}
                        </span>
                      </td>
                      <td style={{ fontSize: 12, color: 'var(--text-muted)' }}>
                        {formatFullTime(k.last_used_at)}
                      </td>
                      <td>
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
            <h3 className="card-title">修改管理员密码</h3>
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
          <h3 className="card-title">REST API 调用示例（/api/v1/*）</h3>
        </div>
        <div className="code-box">{`# 1. 查询设备列表
curl -H "Authorization: Bearer <API_KEY>" "${origin}/api/v1/devices"

# 2. 查询最新短信
curl -H "Authorization: Bearer <API_KEY>" "${origin}/api/v1/messages?limit=20"

# 3. 远程选卡发短信
curl -X POST "${origin}/api/v1/messages/send" \\
  -H "Authorization: Bearer <API_KEY>" \\
  -H "Content-Type: application/json" \\
  -d '{"device_id":"<DEVICE_ID>","slot":1,"to":"10086","text":"CXLL"}'

# 4. 触发历史短信同步
curl -X POST -H "Authorization: Bearer <API_KEY>" "${origin}/api/v1/devices/<DEVICE_ID>/sync"`}</div>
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
