import { useEffect, useState, type FormEvent } from 'react';
import type { CommercialAccountView, EngineerAssistOrderView } from '../shared/types';
import { AppDialog, useToast } from '../shared/ui';

interface MembershipDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

export function MembershipDialog({
  open,
  onOpenChange,
}: MembershipDialogProps) {
  const [account, setAccount] = useState<CommercialAccountView | null>(null);
  const [unlocking, setUnlocking] = useState(false);
  const { showToast } = useToast();

  useEffect(() => {
    if (!open || !window.milobid?.commercial) return;
    let active = true;
    void window.milobid.commercial.getAccount().then((res) => {
      if (active) setAccount(res);
    }).catch(() => {
      // fallback gracefully if backend commercial account endpoint is offline
    });
    return () => { active = false; };
  }, [open]);

  const handleUnlockCurrent = async () => {
    if (!window.milobid?.commercial || !account?.projectId) return;
    setUnlocking(true);
    try {
      const updated = await window.milobid.commercial.unlockExport(account.projectId);
      setAccount(updated);
      showToast(`已消耗 ${account.unlockCost} 点额度解锁当前项目完整 Word 导出`, 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '解锁失败', 'error');
    } finally {
      setUnlocking(false);
    }
  };

  const presets = account?.modelPresets || [];

  return (
    <AppDialog
      open={open}
      onOpenChange={onOpenChange}
      kicker="MiloBid 账户与模型预设"
      title="工作区额度与可用模型一览"
      description="所有编标流程、预提示词与质检能力完全统一；不同项目与多方案可按需选择管理员配置的任意模型预设。"
      actions={
        <button type="button" className="primary-action" onClick={() => onOpenChange(false)}>
          知道了
        </button>
      }
    >
      <div className="mb-commercial-note">
        {account ? (
          <div className="mb-account-summary-inline">
            <div>
              <strong>当前可用额度：{account.creditsBalance} 点</strong>
              <span>
                {account.requireUnlockPay
                  ? account.projectUnlocked
                    ? '当前工作区已开启付费交付模式 · 本项目完整版 Word 下载已解锁。'
                    : `当前工作区已开启付费交付模式 · 未解锁项目仅支持前 ${account.previewPageLimit} 页 PDF 预览（解锁需 ${account.unlockCost} 点）。`
                  : '当前工作区处于试用体验模式，不扣减额度即可直接下载完整 Word。'}
              </span>
            </div>
            {account.requireUnlockPay && !account.projectUnlocked && account.projectId && (
              <button
                type="button"
                className="primary-action"
                disabled={unlocking}
                onClick={() => void handleUnlockCurrent()}
              >
                {unlocking ? '解锁中…' : `消耗 ${account.unlockCost} 点解锁当前项目`}
              </button>
            )}
          </div>
        ) : (
          <span>正在读取工作区账户状态…</span>
        )}
      </div>

      <div className="mb-preset-account-list">
        {presets.length > 0 ? (
          presets.map((preset) => {
            const providerText = preset.profileId === 'milorouter' ? 'MiloRouter' : '自定义';
            return (
              <div className="mb-preset-account-row" key={preset.id}>
                <div>
                  <strong>
                    {preset.label}
                    {preset.isDefault ? '（默认）' : ''}
                  </strong>
                  <span>
                    {preset.description?.trim()
                      || (preset.effectiveModel ? `${providerText} · ${preset.effectiveModel}` : providerText)}
                  </span>
                </div>
                <span className={`mb-pill ${preset.available ? 'is-accent' : 'is-neutral'}`}>
                  {preset.available ? '已就绪' : '未配 Key'}
                </span>
              </div>
            );
          })
        ) : (
          <div className="mb-preset-account-row">
            <div>
              <strong>工作区默认模型</strong>
              <span>管理员可在「系统设置 → 文本模型」添加多个模型预设，供项目立项与多方案批量生成按需切换。</span>
            </div>
            <span className="mb-pill is-neutral">默认</span>
          </div>
        )}
      </div>
    </AppDialog>
  );
}

interface EngineerAssistDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  defaultProjectName?: string;
}

const assistServices = [
  { id: 'outline', title: '大纲代编', desc: '资深工程师梳理评分点与子目结构' },
  { id: 'refine', title: '方案与图件精修', desc: '施工组织、进度网络图与平面图把关' },
  { id: 'turnkey', title: '专人全包交付', desc: '多方案模拟评分择优，成品邮箱直发' },
] as const;

const assistStatusLabel: Record<EngineerAssistOrderView['status'], string> = {
  pending: '待受理',
  assigned: '已派单',
  in_progress: '处理中',
  delivered: '已交付',
  closed: '已完结',
};

export function EngineerAssistDialog({
  open,
  onOpenChange,
  defaultProjectName = '',
}: EngineerAssistDialogProps) {
  const [serviceType, setServiceType] = useState<'outline' | 'refine' | 'turnkey'>('outline');
  const [contact, setContact] = useState('');
  const [note, setNote] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [myOrders, setMyOrders] = useState<EngineerAssistOrderView[]>([]);
  const { showToast } = useToast();

  useEffect(() => {
    if (!open || !window.milobid?.commercial) return;
    let active = true;
    void window.milobid.commercial.listAssistOrders().then((res) => {
      if (active) setMyOrders(res.orders || []);
    }).catch(() => {
      // ignore initial history load failure
    });
    return () => { active = false; };
  }, [open]);

  const handleSubmit = async (event: FormEvent) => {
    event.preventDefault();
    if (!contact.trim()) {
      showToast('请填写接收成品或对接用的邮箱 / 手机号', 'info');
      return;
    }
    const chosen = assistServices.find((item) => item.id === serviceType)?.title || '工程师协助';
    if (!window.milobid?.commercial) {
      showToast(`已登记「${chosen}」协助请求，专属工程师将尽快通过 ${contact.trim()} 与您对接`, 'success');
      setNote('');
      onOpenChange(false);
      return;
    }
    setSubmitting(true);
    try {
      const res = await window.milobid.commercial.createAssistOrder({
        serviceType,
        contactInfo: contact.trim(),
        requirementNote: note.trim(),
        deliveryEmail: contact.includes('@') ? contact.trim() : '',
      });
      setMyOrders((prev) => [res.order, ...prev]);
      showToast(`已提交「${chosen}」协助工单（单号 ${res.order.id.slice(0, 8)}），专属工程师将尽快对接`, 'success');
      setNote('');
      onOpenChange(false);
    } catch (error) {
      showToast(error instanceof Error ? error.message : '提交工程师协助工单失败', 'error');
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <AppDialog
      open={open}
      onOpenChange={onOpenChange}
      kicker="工程师 / 投标师协同服务"
      title="呼叫 MiloBid 专业工程师协助"
      description="结合 AI 高效出稿与资深工程专家把关，让复杂项目或不熟悉投标的团队也能稳拿高分。"
      actions={
        <>
          <button type="button" className="secondary-action" onClick={() => onOpenChange(false)} disabled={submitting}>
            取消
          </button>
          <button type="submit" form="mb-engineer-assist-form" className="primary-action" disabled={submitting}>
            {submitting ? '正在提交工单…' : '提交协助需求'}
          </button>
        </>
      }
    >
      <form id="mb-engineer-assist-form" className="mb-assist-form" onSubmit={handleSubmit}>
        <div className="mb-assist-grid">
          {assistServices.map((item) => (
            <button
              key={item.id}
              type="button"
              className={`mb-assist-option${serviceType === item.id ? ' is-selected' : ''}`}
              onClick={() => setServiceType(item.id)}
            >
              <strong>{item.title}</strong>
              <span>{item.desc}</span>
            </button>
          ))}
        </div>

        {defaultProjectName ? (
          <div className="mb-assist-project-ref">
            <span>关联项目</span>
            <strong>{defaultProjectName}</strong>
          </div>
        ) : null}

        <label className="mb-form-field">
          <span>对接手机号 / 接收成品邮箱 *</span>
          <input
            type="text"
            value={contact}
            onChange={(e) => setContact(e.target.value)}
            placeholder="例如：xiao@company.com 或 138xxxx8888"
            required
          />
        </label>

        <label className="mb-form-field">
          <span>项目重难点、截标时间或补充要求</span>
          <textarea
            rows={3}
            value={note}
            onChange={(e) => setNote(e.target.value)}
            placeholder="例如：本周五 17:00 截标，暗标 150 页以内，需重点深化跨河道与高压线防护方案"
          />
        </label>

        {myOrders.length > 0 && (
          <div className="mb-assist-history">
            <strong>最近提交的服务工单</strong>
            <div className="mb-assist-history-list">
              {myOrders.slice(0, 4).map((ord) => (
                <div className="mb-assist-history-row" key={ord.id}>
                  <span>{assistServices.find((s) => s.id === ord.serviceType)?.title || ord.serviceType}</span>
                  <span>{assistStatusLabel[ord.status] || ord.status}{ord.assignedEngineer ? ` · 工程师：${ord.assignedEngineer}` : ''}</span>
                </div>
              ))}
            </div>
          </div>
        )}
      </form>
    </AppDialog>
  );
}

interface DemoGuideDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onStartNow: () => void;
}

export function DemoGuideDialog({ open, onOpenChange, onStartNow }: DemoGuideDialogProps) {
  return (
    <AppDialog
      open={open}
      onOpenChange={onOpenChange}
      kicker="MiloBid 快速上手"
      title="2 分钟掌握综合评分技术标编制流程"
      description="专为工程投标场景设计的 5 阶段引导，首次使用也能一步步顺利出稿。"
      actions={
        <>
          <button type="button" className="secondary-action" onClick={() => onOpenChange(false)}>
            关闭
          </button>
          <button
            type="button"
            className="primary-action"
            onClick={() => {
              onOpenChange(false);
              onStartNow();
            }}
          >
            立即进入编制向导
          </button>
        </>
      }
    >
      <ol className="mb-demo-steps">
        <li>
          <strong>1. 立项与资料投喂</strong>
          <span>将招标文件、图纸、清单及补充资料一次性拖入上传，选择明标/暗标及是否启用商务材料。</span>
        </li>
        <li>
          <strong>2. 招标解析与现场参数</strong>
          <span>AI 自动提取评分办法与废标红线；您可补充工期、项目规模及高压线/河道/国道等现场工况。</span>
        </li>
        <li>
          <strong>3. 评分大纲与版式预览</strong>
          <span>按评分点权重核对目录结构、增删子目并确认排版模板，点击「确认大纲，开始生成技术标」。</span>
        </li>
        <li>
          <strong>4. 正文编写与施工图件</strong>
          <span>顶部常驻进度条实时展示已生成章节与预计耗时，支持暂停续传与单节精修，并接入进度计划与平面图。</span>
        </li>
        <li>
          <strong>5. 一致性校对、模拟评分与交付</strong>
          <span>按高/中/低风险修正工期与规模冲突，对照评分办法模拟打分择优后，一键预览并下载 Word。</span>
        </li>
      </ol>
    </AppDialog>
  );
}
