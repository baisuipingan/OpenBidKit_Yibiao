import { useEffect, useMemo, useState } from 'react';
import type {
  AssistOrderStatus,
  AssistServiceType,
  CommercialAccountView,
  CommercialPlanTier,
  CreditTransactionView,
  EmailDeliveryLogView,
  EngineerAssistOrderView,
} from '../../../shared/types';
import { AppSelect, AppSwitch, useToast } from '../../../shared/ui';

type CommercialSubTab = 'orders' | 'billing' | 'smtp';

const SERVICE_TYPE_LABEL: Record<AssistServiceType, string> = {
  outline: '大纲代编',
  refine: '方案与图件精修',
  turnkey: '专人全包交付',
};

const ORDER_STATUS_META: Record<AssistOrderStatus, { label: string; className: string }> = {
  pending: { label: '待受理', className: 'is-pending' },
  assigned: { label: '已派单', className: 'is-assigned' },
  in_progress: { label: '处理中', className: 'is-progress' },
  delivered: { label: '已交付', className: 'is-delivered' },
  closed: { label: '已完结', className: 'is-closed' },
};

const PLAN_TIER_OPTIONS: Array<{ value: CommercialPlanTier; label: string }> = [
  { value: 'trial', label: '体验试用版' },
  { value: 'standard', label: '标准版' },
  { value: 'enterprise', label: '企业团队版' },
];

const REASON_LABELS: Record<string, string> = {
  recharge: '管理员额度充值',
  unlock_export: '解锁完整版 Word 导出',
  generate_bid: '标书生成扣减',
  generate_silver: '标书生成扣减',
  generate_gold: '标书生成扣减',
};

function formatTime(iso?: string): string {
  if (!iso) return '—';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toLocaleString('zh-CN', { hour12: false });
}

interface OrderDraft {
  status: AssistOrderStatus;
  assignedEngineer: string;
  deliveryEmail: string;
}

export default function CommercialOperationsPanel() {
  const { showToast } = useToast();
  const commercialApi = window.milobid?.commercial;

  const [subTab, setSubTab] = useState<CommercialSubTab>('orders');
  const [loading, setLoading] = useState(true);
  const [account, setAccount] = useState<CommercialAccountView | null>(null);
  const [orders, setOrders] = useState<EngineerAssistOrderView[]>([]);
  const [orderFilter, setOrderFilter] = useState<AssistOrderStatus | ''>('');
  const [orderDrafts, setOrderDrafts] = useState<Record<string, OrderDraft>>({});
  const [savingOrderId, setSavingOrderId] = useState<string | null>(null);

  const [planTier, setPlanTier] = useState<CommercialPlanTier>('trial');
  const [requireUnlockPay, setRequireUnlockPay] = useState(false);
  const [savingCommercial, setSavingCommercial] = useState(false);
  const [rechargeAmount, setRechargeAmount] = useState('20');
  const [recharging, setRecharging] = useState(false);

  const [smtpHost, setSmtpHost] = useState('');
  const [smtpPort, setSmtpPort] = useState('465');
  const [smtpUsername, setSmtpUsername] = useState('');
  const [smtpPassword, setSmtpPassword] = useState('');
  const [smtpHasPassword, setSmtpHasPassword] = useState(false);
  const [smtpMaskedPassword, setSmtpMaskedPassword] = useState('');
  const [smtpFromEmail, setSmtpFromEmail] = useState('');
  const [smtpFromName, setSmtpFromName] = useState('MiloBid 标书交付助手');
  const [smtpUseTls, setSmtpUseTls] = useState(true);
  const [savingSmtp, setSavingSmtp] = useState(false);
  const [testRecipient, setTestRecipient] = useState('');
  const [testingSmtp, setTestingSmtp] = useState(false);

  const [emailLogs, setEmailLogs] = useState<EmailDeliveryLogView[]>([]);

  const pendingOrdersCount = useMemo(
    () => orders.filter((item) => item.status === 'pending' || item.status === 'assigned').length,
    [orders],
  );

  const applyAccount = (acc: CommercialAccountView) => {
    setAccount(acc);
    setPlanTier(acc.planTier);
    setRequireUnlockPay(Boolean(acc.requireUnlockPay));
    setSmtpHost(acc.smtp?.host || '');
    setSmtpPort(String(acc.smtp?.port || 465));
    setSmtpUsername(acc.smtp?.username || '');
    setSmtpHasPassword(Boolean(acc.smtp?.hasPassword));
    setSmtpMaskedPassword(acc.smtp?.maskedPassword || '');
    setSmtpPassword('');
    setSmtpFromEmail(acc.smtp?.fromEmail || '');
    setSmtpFromName(acc.smtp?.fromName || 'MiloBid 标书交付助手');
    setSmtpUseTls(acc.smtp?.useTls ?? true);
  };

  const syncOrderDrafts = (list: EngineerAssistOrderView[]) => {
    setOrders(list);
    setOrderDrafts((prev) => {
      const next: Record<string, OrderDraft> = {};
      for (const order of list) {
        next[order.id] = prev[order.id] ?? {
          status: order.status,
          assignedEngineer: order.assignedEngineer || '',
          deliveryEmail: order.deliveryEmail || '',
        };
      }
      return next;
    });
  };

  const loadAll = async (statusFilter = orderFilter) => {
    if (!commercialApi) {
      setLoading(false);
      return;
    }
    setLoading(true);
    try {
      const [accRes, ordersRes, logsRes] = await Promise.all([
        commercialApi.getAccount(),
        commercialApi.listAssistOrders(statusFilter),
        commercialApi.listEmailLogs(),
      ]);
      applyAccount(accRes);
      syncOrderDrafts(ordersRes.orders || []);
      setEmailLogs(logsRes.logs || []);
    } catch (error) {
      showToast(error instanceof Error ? error.message : '加载运营数据失败', 'error');
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void loadAll(orderFilter);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [orderFilter]);

  const handleUpdateOrder = async (orderId: string) => {
    if (!commercialApi) return;
    const draft = orderDrafts[orderId];
    if (!draft) return;
    setSavingOrderId(orderId);
    try {
      const res = await commercialApi.updateAssistOrder(orderId, {
        status: draft.status,
        assignedEngineer: draft.assignedEngineer.trim(),
        deliveryEmail: draft.deliveryEmail.trim(),
      });
      setOrders((prev) => prev.map((item) => (item.id === orderId ? res.order : item)));
      showToast('工单状态与指派信息已更新', 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '更新工单失败', 'error');
    } finally {
      setSavingOrderId(null);
    }
  };

  const handleSaveCommercialConfig = async () => {
    if (!commercialApi) return;
    setSavingCommercial(true);
    try {
      const updated = await commercialApi.updateConfig({
        planTier,
        requireUnlockPay,
      });
      applyAccount(updated);
      showToast('会员策略与解锁开关已保存', 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '保存会员策略失败', 'error');
    } finally {
      setSavingCommercial(false);
    }
  };

  const handleRecharge = async (deltaValue?: number) => {
    if (!commercialApi) return;
    const delta = deltaValue ?? Number.parseInt(rechargeAmount, 10);
    if (!Number.isInteger(delta) || delta <= 0) {
      showToast('请输入正整数充值点数', 'info');
      return;
    }
    setRecharging(true);
    try {
      const updated = await commercialApi.recharge({ delta });
      applyAccount(updated);
      showToast(`已成功充值 ${delta} 点额度，当前余额 ${updated.creditsBalance} 点`, 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '充值失败', 'error');
    } finally {
      setRecharging(false);
    }
  };

  const handleSaveSmtp = async (clearPassword = false) => {
    if (!commercialApi) return;
    const port = Number.parseInt(smtpPort, 10);
    if (!smtpHost.trim()) {
      showToast('请填写发信服务器地址', 'info');
      return;
    }
    if (!Number.isInteger(port) || port < 1 || port > 65535) {
      showToast('服务器端口须在 1 至 65535 之间', 'info');
      return;
    }
    setSavingSmtp(true);
    try {
      const res = await commercialApi.saveSmtp({
        host: smtpHost.trim(),
        port,
        username: smtpUsername.trim(),
        password: clearPassword ? '' : smtpPassword,
        clearPassword,
        fromEmail: smtpFromEmail.trim() || smtpUsername.trim(),
        fromName: smtpFromName.trim(),
        useTls: smtpUseTls,
      });
      setSmtpHasPassword(res.smtp.hasPassword);
      setSmtpMaskedPassword(res.smtp.maskedPassword || '');
      setSmtpPassword('');
      setAccount((prev: CommercialAccountView | null) => (prev ? { ...prev, smtp: res.smtp } : prev));
      showToast(clearPassword ? '已清除发信密码' : '邮件发信配置已加密保存', 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '保存发信配置失败', 'error');
    } finally {
      setSavingSmtp(false);
    }
  };

  const handleTestSmtp = async () => {
    if (!commercialApi) return;
    if (!testRecipient.trim()) {
      showToast('请输入用于接收测试邮件的邮箱地址', 'info');
      return;
    }
    setTestingSmtp(true);
    try {
      const res = await commercialApi.testSmtp(testRecipient.trim());
      showToast(res.message || '测试邮件发送成功', 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '发送测试邮件失败', 'error');
    } finally {
      setTestingSmtp(false);
    }
  };

  if (!commercialApi) {
    return (
      <section className="settings-page-section">
        <div className="mb-ops-section-head">
          <div>
            <h3>服务工单与商业化运营</h3>
            <p>当前环境未启用商业化运维接口（仅 Web 服务端模式可用）。</p>
          </div>
        </div>
      </section>
    );
  }

  return (
    <div className="mb-commercial-ops">
      {/* 顶部清晰子视图切换，避免单页堆砌三类不同职能 */}
      <div className="mb-ops-subtabs" role="tablist" aria-label="运营与交付管理模块">
        <button
          type="button"
          role="tab"
          aria-selected={subTab === 'orders'}
          className={`mb-ops-subtab${subTab === 'orders' ? ' is-active' : ''}`}
          onClick={() => setSubTab('orders')}
        >
          <span>工程师服务工单</span>
          <em className="mb-ops-subtab-badge">{pendingOrdersCount > 0 ? `${pendingOrdersCount} 待跟进` : `${orders.length}`}</em>
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={subTab === 'billing'}
          className={`mb-ops-subtab${subTab === 'billing' ? ' is-active' : ''}`}
          onClick={() => setSubTab('billing')}
        >
          <span>会员额度与解锁策略</span>
          <em className="mb-ops-subtab-badge is-accent">{account?.creditsBalance ?? 20} 点</em>
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={subTab === 'smtp'}
          className={`mb-ops-subtab${subTab === 'smtp' ? ' is-active' : ''}`}
          onClick={() => setSubTab('smtp')}
        >
          <span>成品邮箱交付 (SMTP)</span>
          <em className={`mb-ops-subtab-badge${account?.smtp?.configured ? ' is-ready' : ''}`}>
            {account?.smtp?.configured ? '已配置' : '待配置'}
          </em>
        </button>
      </div>

      {/* 子视图 1：工程师协助服务工单 */}
      {subTab === 'orders' && (
        <section className="settings-page-section">
          <div className="mb-ops-section-head">
            <div>
              <h3>工程师协助服务工单</h3>
              <p>统一管理工作区用户提交的大纲代编、图件精修与全包交付请求，支持指派工程师并实时更新交付状态。</p>
            </div>
            <div className="mb-ops-head-actions">
              <AppSelect
                className="mb-field-select"
                value={orderFilter}
                onValueChange={(val) => setOrderFilter(val as AssistOrderStatus | '')}
                aria-label="筛选工单状态"
                options={[
                  { value: '', label: '全部状态' },
                  { value: 'pending', label: '待受理' },
                  { value: 'assigned', label: '已派单' },
                  { value: 'in_progress', label: '处理中' },
                  { value: 'delivered', label: '已交付' },
                  { value: 'closed', label: '已完结' },
                ]}
              />
              <button type="button" className="secondary-action" onClick={() => void loadAll(orderFilter)} disabled={loading}>
                {loading ? '刷新中…' : '刷新列表'}
              </button>
            </div>
          </div>

          <div className="mb-ops-section-body">
            {orders.length === 0 ? (
              <div className="mb-ops-empty">
                <strong>{loading ? '正在加载工单记录…' : '暂无工程师协助工单'}</strong>
                <span>用户在标书编制页点击「工程师协助」提交需求后，工单将实时同步显示在此处。</span>
              </div>
            ) : (
              <div className="mb-orders-list">
                {orders.map((order) => {
                  const draft = orderDrafts[order.id] ?? {
                    status: order.status,
                    assignedEngineer: order.assignedEngineer || '',
                    deliveryEmail: order.deliveryEmail || '',
                  };
                  const statusMeta = ORDER_STATUS_META[order.status] ?? ORDER_STATUS_META.pending;
                  const isSaving = savingOrderId === order.id;
                  return (
                    <div className="mb-order-row" key={order.id}>
                      <div className="mb-order-meta">
                        <div className="mb-order-title-line">
                          <span className={`mb-order-status-pill ${statusMeta.className}`}>{statusMeta.label}</span>
                          <strong>{SERVICE_TYPE_LABEL[order.serviceType] || order.serviceType}</strong>
                          {order.projectName && <span className="mb-order-chip">项目：{order.projectName}</span>}
                          <span className="mb-order-time">{formatTime(order.createdAt)}</span>
                        </div>
                        <div className="mb-order-contact">
                          <span>联系方式：{order.contactInfo}</span>
                          {(order.requesterName || order.requesterEmail) && (
                            <span>提交人：{order.requesterName || order.requesterEmail}</span>
                          )}
                        </div>
                        {order.requirementNote && (
                          <p className="mb-order-note">{order.requirementNote}</p>
                        )}
                      </div>

                      <div className="mb-order-controls">
                        <label>
                          <span>指派工程师</span>
                          <input
                            className="mb-field-input"
                            type="text"
                            placeholder="输入接单工程师姓名"
                            value={draft.assignedEngineer}
                            onChange={(event) =>
                              setOrderDrafts((prev) => ({
                                ...prev,
                                [order.id]: { ...draft, assignedEngineer: event.target.value },
                              }))
                            }
                          />
                        </label>
                        <label>
                          <span>成品交付邮箱</span>
                          <input
                            className="mb-field-input"
                            type="email"
                            placeholder="填写接收成品的目标邮箱"
                            value={draft.deliveryEmail}
                            onChange={(event) =>
                              setOrderDrafts((prev) => ({
                                ...prev,
                                [order.id]: { ...draft, deliveryEmail: event.target.value },
                              }))
                            }
                          />
                        </label>
                        <label>
                          <span>流转状态</span>
                          <AppSelect
                            className="mb-field-select"
                            aria-label="流转状态"
                            value={draft.status}
                            onValueChange={(val) =>
                              setOrderDrafts((prev) => ({
                                ...prev,
                                [order.id]: { ...draft, status: val as AssistOrderStatus },
                              }))
                            }
                            options={[
                              { value: 'pending', label: '待受理' },
                              { value: 'assigned', label: '已派单' },
                              { value: 'in_progress', label: '处理中' },
                              { value: 'delivered', label: '已交付' },
                              { value: 'closed', label: '已完结' },
                            ]}
                          />
                        </label>
                        <button
                          type="button"
                          className="primary-action"
                          disabled={isSaving}
                          onClick={() => void handleUpdateOrder(order.id)}
                        >
                          {isSaving ? '保存中…' : '更新工单'}
                        </button>
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </div>
        </section>
      )}

      {/* 子视图 2：会员额度与付费解锁策略 */}
      {subTab === 'billing' && (
        <>
          <section className="settings-page-section">
            <div className="mb-ops-section-head">
              <div>
                <h3>会员档位与付费解锁策略</h3>
                <p>
                  试用阶段默认关闭付费拦截，不阻塞体验；正式对外运营开启后，未解锁项目仅开放前 {account?.previewPageLimit ?? 5} 页 PDF 在线预览，扣减额度后即可下载完整 Word 并发送至邮箱。
                </p>
              </div>
              <div className="mb-credits-badge">
                <span>工作区可用额度</span>
                <strong>{account?.creditsBalance ?? 20} 点</strong>
              </div>
            </div>

            <div className="settings-list">
              <label className="settings-row">
                <div className="settings-row-copy">
                  <strong>当前订阅套餐档位</strong>
                  <span>用于标识本工作区的服务版本与会员权益</span>
                </div>
                <AppSelect
                  aria-label="当前订阅套餐档位"
                  value={planTier}
                  onValueChange={(val) => setPlanTier(val as CommercialPlanTier)}
                  options={PLAN_TIER_OPTIONS}
                />
              </label>

              <div className="settings-row">
                <div className="settings-row-copy">
                  <strong>开启「试看 + 扣减额度解锁完整导出」</strong>
                  <span>开启后，单个项目首次解锁完整 Word（.docx）与邮箱交付将扣减 {account?.unlockCost ?? 1} 点额度</span>
                </div>
                <div className="mb-switch-align">
                  <AppSwitch
                    checked={requireUnlockPay}
                    onCheckedChange={setRequireUnlockPay}
                    aria-label="开启试看与付费解锁完整导出"
                  />
                  <span className="mb-switch-status">{requireUnlockPay ? '已开启付费交付保护' : '试用免扣费模式'}</span>
                </div>
              </div>
            </div>

            <div className="mb-ops-section-footer">
              <button
                type="button"
                className="primary-action"
                disabled={savingCommercial}
                onClick={() => void handleSaveCommercialConfig()}
              >
                {savingCommercial ? '保存中…' : '保存套餐与解锁策略'}
              </button>
            </div>
          </section>

          <section className="settings-page-section">
            <div className="mb-ops-section-head">
              <div>
                <h3>人工额度充值与变动台账</h3>
                <p>管理员可直接为当前工作区补发可用点数，每次充值与项目解锁均自动记录明细流水。</p>
              </div>
            </div>

            <div className="settings-list">
              <div className="settings-row">
                <div className="settings-row-copy">
                  <strong>充值点数</strong>
                  <span>输入要增加的点数，或使用右侧快捷额度按钮一键入账</span>
                </div>
                <div className="mb-recharge-inline">
                  <input
                    className="mb-field-input"
                    type="number"
                    min={1}
                    max={100000}
                    value={rechargeAmount}
                    onChange={(event) => setRechargeAmount(event.target.value)}
                    aria-label="充值点数"
                  />
                  <button type="button" className="secondary-action" disabled={recharging} onClick={() => void handleRecharge()}>
                    {recharging ? '处理中…' : '确认充值'}
                  </button>
                  <button type="button" className="secondary-action" disabled={recharging} onClick={() => void handleRecharge(10)}>
                    +10 点
                  </button>
                  <button type="button" className="secondary-action" disabled={recharging} onClick={() => void handleRecharge(50)}>
                    +50 点
                  </button>
                </div>
              </div>
            </div>

            <div className="mb-ops-section-body">
              {account && account.transactions.length > 0 ? (
                <div className="mb-ledger-box">
                  <div className="mb-ledger-head">
                    <span>变动原因</span>
                    <span>额度变动与余额</span>
                    <span>时间</span>
                  </div>
                  <div className="mb-ledger-list">
                    {account.transactions.slice(0, 10).map((tx: CreditTransactionView) => (
                      <div className="mb-ledger-item" key={tx.id}>
                        <span>{REASON_LABELS[tx.reason] || tx.reason}</span>
                        <span className={tx.delta >= 0 ? 'is-plus' : 'is-minus'}>
                          {tx.delta >= 0 ? `+${tx.delta}` : tx.delta} 点（余额 {tx.balanceAfter} 点）
                        </span>
                        <span className="mb-order-time">{formatTime(tx.createdAt)}</span>
                      </div>
                    ))}
                  </div>
                </div>
              ) : (
                <div className="mb-ops-empty">
                  <strong>暂无额度流水记录</strong>
                  <span>完成充值或项目导出解锁后，台账明细将在此展示。</span>
                </div>
              )}
            </div>
          </section>
        </>
      )}

      {/* 子视图 3：SMTP 成品邮件交付配置 */}
      {subTab === 'smtp' && (
        <section className="settings-page-section">
          <div className="mb-ops-section-head">
            <div>
              <h3>成品邮箱交付通道（SMTP）</h3>
              <p>配置企业发信邮箱后，用户可在交付页一键将最新 Word 成品发送至目标邮箱；发信授权码将加密存储于服务端，大文件自动切换为有效期 72 小时的专属下载链接。</p>
            </div>
            <span className={`mb-order-status-pill ${account?.smtp?.configured ? 'is-delivered' : 'is-pending'}`}>
              {account?.smtp?.configured ? '发信通道已就绪' : '尚未配置发信通道'}
            </span>
          </div>

          <div className="settings-list">
            <label className="settings-row">
              <div className="settings-row-copy">
                <strong>SMTP 服务器地址</strong>
                <span>例如企业微信邮箱 smtp.exmail.qq.com 或阿里云企业邮 smtp.qiye.aliyun.com</span>
              </div>
              <input
                type="text"
                placeholder="smtp.exmail.qq.com"
                value={smtpHost}
                onChange={(e) => setSmtpHost(e.target.value)}
              />
            </label>

            <label className="settings-row">
              <div className="settings-row-copy">
                <strong>服务端口</strong>
                <span>推荐使用加密端口 465（隐式 TLS）或 587（STARTTLS）</span>
              </div>
              <input
                type="number"
                min={1}
                max={65535}
                value={smtpPort}
                onChange={(e) => setSmtpPort(e.target.value)}
              />
            </label>

            <label className="settings-row">
              <div className="settings-row-copy">
                <strong>发信账号</strong>
                <span>通常与发件人邮箱一致</span>
              </div>
              <input
                type="text"
                placeholder="bid-delivery@company.com"
                value={smtpUsername}
                onChange={(e) => setSmtpUsername(e.target.value)}
              />
            </label>

            <label className="settings-row">
              <div className="settings-row-copy">
                <strong>SMTP 授权码 / 密码</strong>
                <span>{smtpHasPassword && smtpMaskedPassword ? `当前已加密保存（${smtpMaskedPassword}），留空保存将保持不变` : '请输入邮箱服务商提供的客户端专用授权码或登录密码'}</span>
              </div>
              <input
                type="password"
                placeholder={smtpHasPassword ? '留空保持原密码不变' : '输入邮箱授权码或密码'}
                value={smtpPassword}
                onChange={(e) => setSmtpPassword(e.target.value)}
              />
            </label>

            <label className="settings-row">
              <div className="settings-row-copy">
                <strong>发件人邮箱</strong>
                <span>收件方看到的发件邮箱地址</span>
              </div>
              <input
                type="email"
                placeholder="noreply@company.com"
                value={smtpFromEmail}
                onChange={(e) => setSmtpFromEmail(e.target.value)}
              />
            </label>

            <label className="settings-row">
              <div className="settings-row-copy">
                <strong>发件人显示名称</strong>
                <span>用于邮件列表显示的品牌署名</span>
              </div>
              <input
                type="text"
                placeholder="MiloBid 标书交付助手"
                value={smtpFromName}
                onChange={(e) => setSmtpFromName(e.target.value)}
              />
            </label>

            <div className="settings-row">
              <div className="settings-row-copy">
                <strong>启用 TLS / STARTTLS 加密传输</strong>
                <span>建议保持开启，保障标书附件传输链路安全</span>
              </div>
              <div className="mb-switch-align">
                <AppSwitch
                  checked={smtpUseTls}
                  onCheckedChange={setSmtpUseTls}
                  aria-label="启用 TLS 加密传输"
                />
                <span className="mb-switch-status">{smtpUseTls ? '已开启加密' : '明文连接'}</span>
              </div>
            </div>

            <div className="settings-row">
              <div className="settings-row-copy">
                <strong>连通性测试</strong>
                <span>先保存配置，再向指定邮箱发送一封测试邮件验证通道是否通畅</span>
              </div>
              <div className="mb-test-mail-inline">
                <input
                  type="email"
                  placeholder="输入测试收件邮箱"
                  value={testRecipient}
                  onChange={(e) => setTestRecipient(e.target.value)}
                />
                <button type="button" className="secondary-action" disabled={testingSmtp} onClick={() => void handleTestSmtp()}>
                  {testingSmtp ? '发送中…' : '发测试邮件'}
                </button>
              </div>
            </div>
          </div>

          <div className="mb-ops-section-footer">
            <button type="button" className="primary-action" disabled={savingSmtp} onClick={() => void handleSaveSmtp(false)}>
              {savingSmtp ? '保存中…' : '保存发信配置'}
            </button>
            {smtpHasPassword && (
              <button type="button" className="secondary-action" disabled={savingSmtp} onClick={() => void handleSaveSmtp(true)}>
                清除已存密码
              </button>
            )}
          </div>

          {emailLogs.length > 0 && (
            <div className="mb-ops-section-body">
              <div className="mb-ledger-box">
                <div className="mb-ledger-head">
                  <span>收件邮箱</span>
                  <span>投递状态</span>
                  <span>发送时间</span>
                </div>
                <div className="mb-ledger-list">
                  {emailLogs.slice(0, 8).map((log) => (
                    <div className="mb-ledger-item" key={log.id}>
                      <span>{log.recipientEmail}</span>
                      <span className={log.status === 'sent' ? 'is-plus' : log.status === 'failed' ? 'is-minus' : ''}>
                        {log.status === 'sent' ? '投递成功' : log.status === 'failed' ? `发送失败：${log.errorMessage || '请检查 SMTP 配置'}` : '排队发送中'}
                      </span>
                      <span className="mb-order-time">{formatTime(log.sentAt || log.createdAt)}</span>
                    </div>
                  ))}
                </div>
              </div>
            </div>
          )}
        </section>
      )}
    </div>
  );
}
