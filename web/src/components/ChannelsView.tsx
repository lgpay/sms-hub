import { useState, type FormEvent } from 'react'
import { api } from '../api'
import type {
  Channel,
  ChannelType,
  Device,
  FeishuConfig,
  ForwardLog,
  WeComConfig,
  WebhookConfig,
} from '../types'
import { formatFullTime } from '../utils/otp'

interface Props {
  devices: Device[]
  channels: Channel[]
  logs: ForwardLog[]
  onChanged: () => void
}

const CHANNEL_LABELS: Record<ChannelType, string> = {
  wecom_app: '企业微信自建应用',
  feishu_app: '飞书自建应用',
  webhook: '通用 Webhook',
}

export function ChannelsView({ devices, channels, logs, onChanged }: Props) {
  const [showModal, setShowModal] = useState(false)
  const [editingId, setEditingId] = useState<string | null>(null)
  const [name, setName] = useState('')
  const [type, setType] = useState<ChannelType>('wecom_app')
  const [enabled, setEnabled] = useState(true)
  const [scopeAll, setScopeAll] = useState(true)
  const [scopeDeviceIds, setScopeDeviceIds] = useState<string[]>([])

  // WeCom fields
  const [corpId, setCorpId] = useState('')
  const [corpSecret, setCorpSecret] = useState('')
  const [agentId, setAgentId] = useState('')
  const [toUser, setToUser] = useState('@all')
  const [wecomMsgType, setWecomMsgType] = useState<'text' | 'markdown'>('text')

  // Feishu fields
  const [appId, setAppId] = useState('')
  const [appSecret, setAppSecret] = useState('')
  const [receiveIdType, setReceiveIdType] = useState<'open_id' | 'user_id' | 'chat_id'>('open_id')
  const [receiveId, setReceiveId] = useState('')
  const [feishuMsgType, setFeishuMsgType] = useState<'interactive' | 'post'>('interactive')

  // Webhook fields
  const [webhookUrl, setWebhookUrl] = useState('')
  const [webhookSecret, setWebhookSecret] = useState('')
  const [webhookHeadersText, setWebhookHeadersText] = useState('')

  const [testingId, setTestingId] = useState('')
  const [notice, setNotice] = useState('')
  const [error, setError] = useState('')

  const openCreate = () => {
    setEditingId(null)
    setName('')
    setType('wecom_app')
    setEnabled(true)
    setScopeAll(true)
    setScopeDeviceIds([])
    setCorpId('')
    setCorpSecret('')
    setAgentId('')
    setToUser('@all')
    setWecomMsgType('text')
    setAppId('')
    setAppSecret('')
    setReceiveIdType('open_id')
    setReceiveId('')
    setFeishuMsgType('interactive')
    setWebhookUrl('')
    setWebhookSecret('')
    setWebhookHeadersText('')
    setShowModal(true)
  }

  const openEdit = (ch: Channel) => {
    setEditingId(ch.id)
    setName(ch.name)
    setType(ch.type)
    setEnabled(ch.enabled)
    if (ch.device_scope === 'all') {
      setScopeAll(true)
      setScopeDeviceIds([])
    } else {
      setScopeAll(false)
      setScopeDeviceIds(ch.device_scope)
    }

    if (ch.type === 'wecom_app') {
      const cfg = ch.config as WeComConfig
      setCorpId(cfg.corp_id || '')
      setCorpSecret('') // Masked; leave empty to keep existing secret
      setAgentId(String(cfg.agent_id || ''))
      setToUser(cfg.to_user || '@all')
      setWecomMsgType(cfg.msg_type || 'text')
    } else if (ch.type === 'feishu_app') {
      const cfg = ch.config as FeishuConfig
      setAppId(cfg.app_id || '')
      setAppSecret('')
      setReceiveIdType(cfg.receive_id_type || 'open_id')
      setReceiveId(cfg.receive_id || '')
      setFeishuMsgType(cfg.msg_type || 'interactive')
    } else {
      const cfg = ch.config as WebhookConfig
      setWebhookUrl(cfg.url || '')
      setWebhookSecret('')
      setWebhookHeadersText(cfg.headers ? JSON.stringify(cfg.headers, null, 2) : '')
    }
    setShowModal(true)
  }

  const toggleScopeDevice = (id: string) => {
    setScopeDeviceIds((prev) =>
      prev.includes(id) ? prev.filter((item) => item !== id) : [...prev, id]
    )
  }

  const handleSave = async (e: FormEvent) => {
    e.preventDefault()
    setError('')
    let config: unknown
    if (type === 'wecom_app') {
      config = {
        corp_id: corpId.trim(),
        corp_secret: corpSecret.trim(),
        agent_id: Number(agentId.trim()),
        to_user: toUser.trim() || '@all',
        msg_type: wecomMsgType,
      }
    } else if (type === 'feishu_app') {
      config = {
        app_id: appId.trim(),
        app_secret: appSecret.trim(),
        receive_id_type: receiveIdType,
        receive_id: receiveId.trim(),
        msg_type: feishuMsgType,
      }
    } else {
      let headers: Record<string, string> | undefined
      if (webhookHeadersText.trim()) {
        try {
          headers = JSON.parse(webhookHeadersText)
        } catch {
          setError('Webhook 自定义 Headers 必须是合法 JSON 对象')
          return
        }
      }
      config = {
        url: webhookUrl.trim(),
        secret: webhookSecret.trim(),
        headers,
      }
    }

    const device_scope: 'all' | string[] = scopeAll ? 'all' : scopeDeviceIds

    try {
      if (editingId) {
        await api.updateChannel(editingId, {
          name: name.trim(),
          enabled,
          device_scope,
          config,
        })
        setNotice('转发通道已更新')
      } else {
        await api.createChannel({
          name: name.trim(),
          type,
          enabled,
          device_scope,
          config,
        })
        setNotice('转发通道已创建')
      }
      setShowModal(false)
      onChanged()
    } catch (err) {
      setError(err instanceof Error ? err.message : '保存失败')
    }
  }

  const handleToggleEnabled = async (ch: Channel) => {
    setError('')
    try {
      await api.updateChannel(ch.id, { enabled: !ch.enabled })
      onChanged()
    } catch (err) {
      setError(err instanceof Error ? err.message : '更新状态失败')
    }
  }

  const handleTest = async (ch: Channel) => {
    setTestingId(ch.id)
    setError('')
    setNotice('')
    try {
      const res = await api.testChannel(ch.id)
      if (res.ok) {
        setNotice(`通道「${ch.name}」测试推送成功`)
      } else {
        setError(`通道「${ch.name}」测试推送失败：${res.error || '未知错误'}`)
      }
      onChanged()
    } catch (err) {
      setError(err instanceof Error ? err.message : '测试请求失败')
    } finally {
      setTestingId('')
    }
  }

  const handleDelete = async (ch: Channel) => {
    if (!window.confirm(`确定删除通道「${ch.name}」？`)) return
    try {
      await api.deleteChannel(ch.id)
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
          <h3 className="card-title">转发通道配置 ({channels.length})</h3>
          <button type="button" className="btn btn-primary" onClick={openCreate}>
            + 新增转发通道
          </button>
        </div>

        {channels.length === 0 ? (
          <div className="empty-state">
            暂无转发通道，支持企业微信自建应用、飞书自建应用、通用 Webhook
          </div>
        ) : (
          <div className="table-wrap">
            <table>
              <thead>
                <tr>
                  <th>通道名称</th>
                  <th>类型</th>
                  <th>生效设备</th>
                  <th>状态</th>
                  <th>操作</th>
                </tr>
              </thead>
              <tbody>
                {channels.map((ch) => (
                  <tr key={ch.id}>
                    <td>
                      <strong>{ch.name}</strong>
                    </td>
                    <td>
                      <span className="badge">{CHANNEL_LABELS[ch.type]}</span>
                    </td>
                    <td>
                      {ch.device_scope === 'all'
                        ? '全部设备'
                        : `${ch.device_scope.length} 台指定设备`}
                    </td>
                    <td>
                      <span className={`badge ${ch.enabled ? 'badge-success' : ''}`}>
                        {ch.enabled ? '已启用' : '已停用'}
                      </span>
                    </td>
                    <td>
                      <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
                        <button
                          type="button"
                          className="btn btn-sm btn-primary"
                          disabled={testingId === ch.id}
                          onClick={() => handleTest(ch)}
                        >
                          {testingId === ch.id ? '推送中...' : '一键测试推送'}
                        </button>
                        <button type="button" className="btn btn-sm" onClick={() => openEdit(ch)}>
                          编辑
                        </button>
                        <button
                          type="button"
                          className="btn btn-sm"
                          onClick={() => handleToggleEnabled(ch)}
                        >
                          {ch.enabled ? '停用' : '启用'}
                        </button>
                        <button
                          type="button"
                          className="btn btn-sm btn-danger"
                          onClick={() => handleDelete(ch)}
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

      <div className="card">
        <div className="card-header">
          <h3 className="card-title">最近转发日志</h3>
        </div>
        {logs.length === 0 ? (
          <div className="empty-state">暂无转发记录</div>
        ) : (
          <div className="table-wrap">
            <table>
              <thead>
                <tr>
                  <th>时间</th>
                  <th>通道</th>
                  <th>状态</th>
                  <th>响应 / 详情</th>
                </tr>
              </thead>
              <tbody>
                {logs.map((l) => (
                  <tr key={l.id}>
                    <td style={{ fontSize: 12, color: 'var(--text-muted)', whiteSpace: 'nowrap' }}>
                      {formatFullTime(l.created_at)}
                    </td>
                    <td>
                      {l.channel_name || l.channel_id}{' '}
                      {l.message_id === '' && <span className="badge">测试</span>}
                    </td>
                    <td>
                      <span
                        className={`badge ${
                          l.status === 'success' ? 'badge-success' : 'badge-danger'
                        }`}
                      >
                        {l.status === 'success' ? '成功' : '失败'}
                      </span>
                    </td>
                    <td style={{ fontSize: 12, wordBreak: 'break-all' }}>{l.response}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>

      {showModal && (
        <div className="modal-backdrop">
          <div className="modal">
            <h3 style={{ marginTop: 0 }}>{editingId ? '编辑转发通道' : '新增转发通道'}</h3>
            <form onSubmit={handleSave}>
              <div className="form-field">
                <label className="form-label">通道名称</label>
                <input
                  className="input"
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  placeholder="例如：我的企微短信通知"
                  required
                />
              </div>

              <div className="form-field">
                <label className="form-label">通道类型</label>
                <select
                  className="select"
                  value={type}
                  disabled={!!editingId}
                  onChange={(e) => setType(e.target.value as ChannelType)}
                >
                  <option value="wecom_app">企业微信自建应用 (wecom_app)</option>
                  <option value="feishu_app">飞书自建应用 (feishu_app)</option>
                  <option value="webhook">通用 Webhook (webhook)</option>
                </select>
              </div>

              {type === 'wecom_app' && (
                <>
                  <div className="form-field">
                    <label className="form-label">Corp ID</label>
                    <input
                      className="input"
                      value={corpId}
                      onChange={(e) => setCorpId(e.target.value)}
                      required
                    />
                  </div>
                  <div className="form-field">
                    <label className="form-label">Corp Secret</label>
                    <input
                      className="input"
                      type="password"
                      value={corpSecret}
                      onChange={(e) => setCorpSecret(e.target.value)}
                      placeholder={editingId ? '已配置密钥，留空表示保持原值不变' : ''}
                      required={!editingId}
                    />
                  </div>
                  <div className="grid-2">
                    <div className="form-field">
                      <label className="form-label">Agent ID</label>
                      <input
                        className="input"
                        value={agentId}
                        onChange={(e) => setAgentId(e.target.value)}
                        required
                      />
                    </div>
                    <div className="form-field">
                      <label className="form-label">消息类型</label>
                      <select
                        className="select"
                        value={wecomMsgType}
                        onChange={(e) => setWecomMsgType(e.target.value as 'text' | 'markdown')}
                      >
                        <option value="text">text（推荐，兼顾微信插件）</option>
                        <option value="markdown">markdown</option>
                      </select>
                    </div>
                  </div>
                  <div className="form-field">
                    <label className="form-label">接收成员 (ToUser)</label>
                    <input
                      className="input"
                      value={toUser}
                      onChange={(e) => setToUser(e.target.value)}
                      placeholder="@all 或 成员ID1|成员ID2"
                    />
                  </div>
                </>
              )}

              {type === 'feishu_app' && (
                <>
                  <div className="form-field">
                    <label className="form-label">App ID</label>
                    <input
                      className="input"
                      value={appId}
                      onChange={(e) => setAppId(e.target.value)}
                      required
                    />
                  </div>
                  <div className="form-field">
                    <label className="form-label">App Secret</label>
                    <input
                      className="input"
                      type="password"
                      value={appSecret}
                      onChange={(e) => setAppSecret(e.target.value)}
                      placeholder={editingId ? '已配置密钥，留空表示保持原值不变' : ''}
                      required={!editingId}
                    />
                  </div>
                  <div className="grid-2">
                    <div className="form-field">
                      <label className="form-label">接收者类型</label>
                      <select
                        className="select"
                        value={receiveIdType}
                        onChange={(e) =>
                          setReceiveIdType(e.target.value as 'open_id' | 'user_id' | 'chat_id')
                        }
                      >
                        <option value="open_id">open_id</option>
                        <option value="user_id">user_id</option>
                        <option value="chat_id">chat_id</option>
                      </select>
                    </div>
                    <div className="form-field">
                      <label className="form-label">消息格式</label>
                      <select
                        className="select"
                        value={feishuMsgType}
                        onChange={(e) =>
                          setFeishuMsgType(e.target.value as 'interactive' | 'post')
                        }
                      >
                        <option value="interactive">interactive（卡片）</option>
                        <option value="post">post（富文本）</option>
                      </select>
                    </div>
                  </div>
                  <div className="form-field">
                    <label className="form-label">接收者 ID (receive_id)</label>
                    <input
                      className="input"
                      value={receiveId}
                      onChange={(e) => setReceiveId(e.target.value)}
                      required
                    />
                  </div>
                </>
              )}

              {type === 'webhook' && (
                <>
                  <div className="form-field">
                    <label className="form-label">Webhook URL</label>
                    <input
                      className="input"
                      type="url"
                      value={webhookUrl}
                      onChange={(e) => setWebhookUrl(e.target.value)}
                      placeholder="https://example.com/webhook/sms"
                      required
                    />
                  </div>
                  <div className="form-field">
                    <label className="form-label">签名 Secret（可选）</label>
                    <input
                      className="input"
                      type="password"
                      value={webhookSecret}
                      onChange={(e) => setWebhookSecret(e.target.value)}
                      placeholder={
                        editingId
                          ? '留空表示保持原值不变'
                          : '用于计算 X-SmsHub-Signature: sha256=...'
                      }
                    />
                  </div>
                  <div className="form-field">
                    <label className="form-label">自定义 Headers（可选 JSON）</label>
                    <textarea
                      className="textarea"
                      rows={2}
                      value={webhookHeadersText}
                      onChange={(e) => setWebhookHeadersText(e.target.value)}
                      placeholder='{"X-Token": "abc"}'
                    />
                  </div>
                </>
              )}

              <div className="form-field">
                <label className="form-label">生效设备范围</label>
                <label style={{ display: 'flex', alignItems: 'center', gap: 8, marginBottom: 6 }}>
                  <input
                    type="checkbox"
                    checked={scopeAll}
                    onChange={(e) => setScopeAll(e.target.checked)}
                  />
                  <span>全部设备</span>
                </label>
                {!scopeAll && (
                  <div style={{ display: 'flex', flexWrap: 'wrap', gap: 10 }}>
                    {devices.map((d) => (
                      <label key={d.id} style={{ display: 'flex', alignItems: 'center', gap: 5 }}>
                        <input
                          type="checkbox"
                          checked={scopeDeviceIds.includes(d.id)}
                          onChange={() => toggleScopeDevice(d.id)}
                        />
                        <span>{d.name}</span>
                      </label>
                    ))}
                  </div>
                )}
              </div>

              <div className="form-field">
                <label style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                  <input
                    type="checkbox"
                    checked={enabled}
                    onChange={(e) => setEnabled(e.target.checked)}
                  />
                  <span>启用该通道</span>
                </label>
              </div>

              <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
                <button type="button" className="btn" onClick={() => setShowModal(false)}>
                  取消
                </button>
                <button type="submit" className="btn btn-primary">
                  保存通道
                </button>
              </div>
            </form>
          </div>
        </div>
      )}
    </div>
  )
}
