import { useEffect, useState, type FormEvent } from 'react'
import QRCode from 'qrcode'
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
  const [modalTab, setModalTab] = useState<'android' | 'ios'>('android')
  const [qrServerUrl, setQrServerUrl] = useState(() => window.location.origin)
  const [qrDataUrl, setQrDataUrl] = useState('')
  const [copiedKey, setCopiedKey] = useState<'' | 'token' | 'url' | 'auth'>('')
  const [testingIos, setTestingIos] = useState(false)
  const [iosTestResult, setIosTestResult] = useState<{ ok: boolean; msg: string } | null>(null)

  const [editing, setEditing] = useState<Device | null>(null)
  const [editName, setEditName] = useState('')
  const [editEnabled, setEditEnabled] = useState(true)
  const [sim1Alias, setSim1Alias] = useState('')
  const [sim2Alias, setSim2Alias] = useState('')

  const [notice, setNotice] = useState('')
  const [error, setError] = useState('')

  useEffect(() => {
    if (!tokenModal) {
      setQrDataUrl('')
      return
    }
    const payload = JSON.stringify({
      server: qrServerUrl.trim() || window.location.origin,
      token: tokenModal.token,
    })
    QRCode.toDataURL(payload, { width: 220, margin: 2 })
      .then((url) => setQrDataUrl(url))
      .catch(() => setQrDataUrl(''))
  }, [tokenModal, qrServerUrl])

  const openTokenModal = (name: string, token: string) => {
    setQrServerUrl(window.location.origin)
    setTokenModal({ name, token })
    setModalTab('android')
    setCopiedKey('')
    setTestingIos(false)
    setIosTestResult(null)
  }

  const handleCopy = async (key: 'token' | 'url' | 'auth', value: string) => {
    const ok = await copyToClipboard(value)
    if (ok) {
      setCopiedKey(key)
      window.setTimeout(() => {
        setCopiedKey((prev) => (prev === key ? '' : prev))
      }, 2000)
    }
  }

  const handleCreate = async (e: FormEvent) => {
    e.preventDefault()
    if (!newName.trim()) return
    setCreating(true)
    setError('')
    try {
      const res = await api.createDevice(newName.trim())
      setNewName('')
      openTokenModal(res.device.name, res.token)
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
    if (!window.confirm(`确定重置设备「${d.name}」的 Token？旧 Token 将立即失效。`)) return
    setError('')
    try {
      const res = await api.resetDeviceToken(d.id)
      openTokenModal(d.name, res.token)
      onChanged()
    } catch (err) {
      setError(err instanceof Error ? err.message : '重置失败')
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
          <h3 className="card-title">添加设备</h3>
        </div>
        <form onSubmit={handleCreate} style={{ display: 'flex', gap: 10, flexWrap: 'wrap' }}>
          <input
            className="input"
            style={{ flex: '1 1 220px', maxWidth: 360 }}
            placeholder="输入设备名称（如：办公手机 / 备用设备 01）"
            value={newName}
            onChange={(e) => setNewName(e.target.value)}
            required
          />
          <button type="submit" className="btn btn-primary" disabled={creating}>
            {creating ? '创建中...' : '+ 添加设备'}
          </button>
        </form>
      </div>

      <div className="card">
        <div className="card-header">
          <h3 className="card-title">已接入设备 ({devices.length})</h3>
        </div>

        {devices.length === 0 ? (
          <div className="empty-state">尚未添加任何设备，请先在上方添加设备获取配对二维码</div>
        ) : (
          <div className="table-wrap">
            <table className="responsive-table">
              <thead>
                <tr>
                  <th>设备名称</th>
                  <th>设备型号 / 系统</th>
                  <th>卡槽与别名</th>
                  <th>最近活跃时间</th>
                  <th>操作</th>
                </tr>
              </thead>
              <tbody>
                {devices.map((d) => (
                  <tr key={d.id}>
                    <td data-label="设备名称">
                      <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
                        <strong>{d.name}</strong>
                        {!d.enabled && <span className="badge badge-danger">已禁用</span>}
                      </div>
                    </td>
                    <td data-label="型号 / 系统" style={{ fontSize: 13 }}>
                      <div>{d.model || '-'}</div>
                      <div style={{ fontSize: 12, color: 'var(--text-muted)' }}>
                        {d.android_version ? `Android ${d.android_version}` : ''}{' '}
                        {d.app_version ? `· v${d.app_version}` : ''}
                      </div>
                    </td>
                    <td data-label="卡槽与别名">
                      <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                        {d.sims?.length ? (
                          d.sims.map((s) => (
                            <span key={s.slot} className="sim-tag">
                              {formatSimBadge(s)}
                              {s.alias && s.carrier ? ` (${s.carrier})` : ''}
                            </span>
                          ))
                        ) : (
                          <span style={{ color: 'var(--text-muted)' }}>首次推送或扫码后更新</span>
                        )}
                      </div>
                    </td>
                    <td data-label="最近活跃" style={{ fontSize: 12, color: 'var(--text-muted)' }}>
                      {formatFullTime(d.last_seen_at)}
                    </td>
                    <td className="td-actions">
                      <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
                        <button type="button" className="btn btn-sm" onClick={() => openEdit(d)}>
                          设置
                        </button>
                        <button
                          type="button"
                          className="btn btn-sm"
                          onClick={() => handleResetToken(d)}
                        >
                          重新配对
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

      {/* One-time Token, Android QR & iOS Shortcuts Modal */}
      {tokenModal &&
        (() => {
          const normalizedBase = (qrServerUrl.trim() || window.location.origin).replace(/\/+$/, '')
          const iosPushUrl = `${normalizedBase}/api/device/sms`
          const iosAuthHeader = `Bearer ${tokenModal.token}`

          const handleIosTestPush = async () => {
            setTestingIos(true)
            setIosTestResult(null)
            try {
              const resp = await fetch('/api/device/sms', {
                method: 'POST',
                headers: {
                  Authorization: iosAuthHeader,
                  'Content-Type': 'application/json',
                },
                body: JSON.stringify({
                  address: 'iOS-Test',
                  body: '【来信】快捷指令连通测试成功，验证码 884210',
                  recipient: '测试收件号码',
                }),
              })
              const data = await resp.json().catch(() => ({}))
              if (!resp.ok) {
                throw new Error(data.error || `HTTP ${resp.status}`)
              }
              setIosTestResult({
                ok: true,
                msg: data.duplicate
                  ? '测试推送已接收（30 秒内重复内容已自动去重）'
                  : '测试推送成功！已写入短信汇总并触发转发规则。',
              })
              onChanged()
            } catch (err) {
              setIosTestResult({
                ok: false,
                msg: err instanceof Error ? err.message : '测试推送失败',
              })
            } finally {
              setTestingIos(false)
            }
          }

          return (
            <div className="modal-backdrop">
              <div className="modal" style={{ maxWidth: 560 }}>
                <h3 style={{ marginTop: 0, marginBottom: 8 }}>设备配对配置（凭证仅展示一次）</h3>
                <div style={{ marginBottom: 12, fontWeight: 600 }}>设备：{tokenModal.name}</div>

                <div className="tab-bar">
                  <button
                    type="button"
                    className={`tab-btn ${modalTab === 'android' ? 'active' : ''}`}
                    onClick={() => setModalTab('android')}
                  >
                    Android 扫码配对
                  </button>
                  <button
                    type="button"
                    className={`tab-btn ${modalTab === 'ios' ? 'active' : ''}`}
                    onClick={() => setModalTab('ios')}
                  >
                    iOS 快捷指令
                  </button>
                </div>

                <div className="form-field">
                  <label className="form-label">服务器地址（可按需修改）</label>
                  <input
                    className="input"
                    value={qrServerUrl}
                    onChange={(e) => setQrServerUrl(e.target.value)}
                  />
                </div>

                {modalTab === 'android' ? (
                  <div>
                    <p style={{ color: 'var(--text-muted)', fontSize: 13, marginBottom: 10 }}>
                      打开手机端「来信」App，点击「<strong>扫码配对服务器</strong>」扫描下方二维码即可完成绑定。
                    </p>
                    {qrDataUrl && (
                      <div
                        style={{
                          display: 'flex',
                          justifyContent: 'center',
                          padding: '12px 0',
                          background: '#f8fafc',
                          borderRadius: 8,
                          border: '1px solid var(--border)',
                          marginBottom: 12,
                        }}
                      >
                        <img src={qrDataUrl} alt="设备配对二维码" style={{ width: 220, height: 220 }} />
                      </div>
                    )}

                    <div className="form-label" style={{ marginBottom: 4 }}>
                      设备凭证（Device Token）
                    </div>
                    <div className="code-box" style={{ marginBottom: 14 }}>
                      {tokenModal.token}
                    </div>

                    <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
                      <button
                        type="button"
                        className="btn btn-primary"
                        onClick={() => handleCopy('token', tokenModal.token)}
                      >
                        {copiedKey === 'token' ? '✓ 已复制 Token' : '一键复制 Token'}
                      </button>
                      <button type="button" className="btn" onClick={() => setTokenModal(null)}>
                        我已配置，关闭
                      </button>
                    </div>
                  </div>
                ) : (
                  <div>
                    <div
                      style={{
                        background: '#f8fafc',
                        border: '1px solid var(--border)',
                        borderRadius: 8,
                        padding: 12,
                        fontSize: 13,
                        marginBottom: 12,
                        lineHeight: 1.6,
                      }}
                    >
                      <div style={{ fontWeight: 600, marginBottom: 4 }}>iPhone 配置步骤（需 iOS 17+ 免确认立即运行）：</div>
                      <div>1. 打开自带「快捷指令」→ 底部「自动化」→「+」→「信息」</div>
                      <div>2. 「信息包含」填入关键词（如 <code>验证码</code> / <code>【</code>，可建多条），选「立即运行」</div>
                      <div>3. 添加动作「获取 URL 内容」，方法选 <strong>POST</strong>，按下方参数填写请求头与 JSON 请求体（多条规则命中同一短信时服务端 30 秒内自动去重）</div>
                    </div>

                    <div className="form-field">
                      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 4 }}>
                        <span className="form-label" style={{ marginBottom: 0 }}>推送 URL（POST）</span>
                        <button type="button" className="btn btn-sm" onClick={() => handleCopy('url', iosPushUrl)}>
                          {copiedKey === 'url' ? '✓ 已复制 URL' : '复制 URL'}
                        </button>
                      </div>
                      <div className="code-box">{iosPushUrl}</div>
                    </div>

                    <div className="form-field">
                      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 4 }}>
                        <span className="form-label" style={{ marginBottom: 0 }}>请求头 Authorization</span>
                        <button type="button" className="btn btn-sm" onClick={() => handleCopy('auth', iosAuthHeader)}>
                          {copiedKey === 'auth' ? '✓ 已复制' : '复制 Authorization'}
                        </button>
                      </div>
                      <div className="code-box">{iosAuthHeader}</div>
                    </div>

                    <div className="form-field">
                      <div className="form-label">请求体（JSON）字段映射</div>
                      <div className="code-box" style={{ whiteSpace: 'pre-wrap', lineHeight: 1.5 }}>
                        {`address   (文本) → 选快捷指令变量「发件人」\nbody      (文本) → 选快捷指令变量「信息内容」\nrecipient (文本，可选) → 选变量「收件人」（收信号码，用于区分不同号码，系统自动归入卡槽）`}
                      </div>
                    </div>

                    {iosTestResult && (
                      <div className={`alert ${iosTestResult.ok ? 'alert-success' : 'alert-error'}`} style={{ marginBottom: 12 }}>
                        {iosTestResult.msg}
                      </div>
                    )}

                    <div style={{ display: 'flex', justifyContent: 'space-between', gap: 8, flexWrap: 'wrap' }}>
                      <button
                        type="button"
                        className="btn btn-primary"
                        disabled={testingIos}
                        onClick={handleIosTestPush}
                      >
                        {testingIos ? '发送中...' : '发送模拟测试推送'}
                      </button>
                      <button type="button" className="btn" onClick={() => setTokenModal(null)}>
                        我已配置，关闭
                      </button>
                    </div>
                  </div>
                )}
              </div>
            </div>
          )
        })()}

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
                  placeholder="例如：主卡 / 工作号（留空则显示运营商名称）"
                  value={sim1Alias}
                  onChange={(e) => setSim1Alias(e.target.value)}
                />
              </div>
              <div className="form-field">
                <label className="form-label">SIM2 自定义别名</label>
                <input
                  className="input"
                  placeholder="例如：副卡 / 业务号（留空则显示运营商名称）"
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
                  <span>允许此设备推送短信</span>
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
