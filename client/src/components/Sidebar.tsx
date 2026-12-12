import * as Tooltip from '@radix-ui/react-tooltip';
import { ExitIcon } from '@radix-ui/react-icons';
import { useState, type ReactElement, type SVGProps } from 'react';
import { PROJECTS_LABEL } from '../app/menuConfig';
import type { SectionId } from '../shared/types/navigation';
import { isDemoAuthBypass, logoutWeb } from '../shared/bridge/web';
import { useCanManageWorkspace } from '../shared/bridge/webSession';
import { AppDialog, useToast } from '../shared/ui';
import { DemoGuideDialog } from './CommercialDialogs';
import ProjectSwitcher from './ProjectSwitcher';
import milobidLogoUrl from '../../assets/brand/milobid-logo.png';
import milobidMarkUrl from '../../assets/brand/milobid-mark.png';

interface SidebarProps {
  activeSection: SectionId;
  developerMode: boolean;
  onSectionChange: (section: SectionId) => void;
  onOpenDashboardWorkspace?: () => void;
  onManageAllProjects?: () => void;
  onOpenMembership: () => void;
  onOpenEngineerAssist: () => void;
}

interface SidebarNavItem {
  id: SectionId;
  label: string;
  badge?: string;
  icon: (props: SVGProps<SVGSVGElement>) => ReactElement;
}

interface SidebarNavGroup {
  title: string;
  items: SidebarNavItem[];
}

const primaryGroups: SidebarNavGroup[] = [
  {
    title: '工作台',
    items: [
      { id: 'dashboard', label: PROJECTS_LABEL, icon: GridIcon },
      { id: 'technical-plan', label: '标书编制', icon: SparkleIcon },
    ],
  },
  {
    title: '资料与模板',
    items: [
      { id: 'document-knowledge-base', label: '文档知识库', icon: BookOpenIcon },
      { id: 'credential-library', label: '企业资信库', icon: ShieldIcon },
      { id: 'template-settings', label: '排版模板中心', icon: LayoutIcon },
    ],
  },
  {
    title: '质检与评标',
    items: [
      { id: 'ai-evaluation', label: 'AI 模拟评标', badge: '新', icon: AwardIcon },
      { id: 'duplicate-check', label: '标书查重', icon: CopyIcon },
      { id: 'rejection-check', label: '废标项检查', icon: AlertIcon },
      { id: 'blind-check', label: '暗标合规检查', icon: EyeOffIcon },
    ],
  },
];

const developerGroup: SidebarNavGroup = {
  title: '扩展与调试',
  items: [
    { id: 'feasibility-report', label: '可行性研究报告', badge: 'Beta', icon: FileIcon },
    { id: 'plugin-manager', label: '插件管理', icon: PluginIcon },
    { id: 'developer-test', label: '开发者测试页', icon: FlaskIcon },
  ],
};

function Sidebar({
  activeSection,
  developerMode,
  onSectionChange,
  onOpenDashboardWorkspace,
  onManageAllProjects,
  onOpenMembership,
  onOpenEngineerAssist,
}: SidebarProps) {
  const [collapsed, setCollapsed] = useState(false);
  const [guideOpen, setGuideOpen] = useState(false);
  const [demoOpen, setDemoOpen] = useState(false);
  const [signingOut, setSigningOut] = useState(false);
  const web = window.milobid.platform === 'web';
  const canManageWorkspace = useCanManageWorkspace();
  const { showToast } = useToast();

  const groups = developerMode ? [...primaryGroups, developerGroup] : primaryGroups;

  const signOut = async () => {
    setSigningOut(true);
    try {
      await logoutWeb();
    } catch (error) {
      showToast(error instanceof Error ? error.message : '退出登录失败', 'error');
      setSigningOut(false);
    }
  };

  const isSectionActive = (id: SectionId) => {
    if (activeSection === id) return true;
    if (id === 'dashboard' && activeSection === 'bid-generation') return true;
    if (id === 'developer-test' && activeSection.startsWith('developer-')) return true;
    return false;
  };

  return (
    <aside className={`sidebar mb-sidebar${collapsed ? ' is-collapsed' : ''}`}>
      <div className="mb-brand-row">
        <button
          type="button"
          className="mb-brand-button"
          onClick={() => onSectionChange('dashboard')}
          title="返回 MiloBid 工程项目"
        >
          {collapsed ? (
            <img src={milobidMarkUrl} alt="MiloBid" className="mb-brand-mark-img" />
          ) : (
            <img src={milobidLogoUrl} alt="MiloBid" className="mb-brand-logo-img" />
          )}
        </button>

        <button
          type="button"
          className="collapse-button mb-collapse-btn"
          onClick={() => setCollapsed((v) => !v)}
          aria-label={collapsed ? '展开侧边栏' : '收起侧边栏'}
          title={collapsed ? '展开侧边栏' : '收起侧边栏'}
        >
          <ChevronIcon className={collapsed ? 'rotate-180' : ''} />
        </button>
      </div>

      {!collapsed ? (
        <div className="mb-switcher-wrap">
          <ProjectSwitcher
            onSwitch={() => {
              if (onOpenDashboardWorkspace) {
                onOpenDashboardWorkspace();
              } else {
                onSectionChange('dashboard');
              }
            }}
            onManageAllProjects={onManageAllProjects}
          />
        </div>
      ) : null}

      <nav className="sidebar-nav mb-sidebar-nav" aria-label="主导航">
        {groups.map((group) => (
          <div key={group.title} className="mb-nav-group">
            {!collapsed ? <div className="mb-nav-group-label">{group.title}</div> : null}
            {group.items.map((item) => {
              const Icon = item.icon;
              const active = isSectionActive(item.id);
              const button = (
                <button
                  key={item.id}
                  type="button"
                  className={`mb-nav-item${active ? ' is-active' : ''}`}
                  onClick={() => onSectionChange(item.id)}
                  aria-label={item.label}
                  aria-current={active ? 'page' : undefined}
                >
                  <span className="mb-nav-item-left">
                    <span className="mb-nav-icon" aria-hidden="true">
                      <Icon />
                    </span>
                    {!collapsed ? <span className="mb-nav-text">{item.label}</span> : null}
                  </span>
                  {!collapsed && item.badge ? (
                    <span className="mb-nav-badge">{item.badge}</span>
                  ) : null}
                </button>
              );
              return collapsed ? wrapTooltip(item.label, button) : button;
            })}
          </div>
        ))}
      </nav>

      <div className="mb-sidebar-bottom">
        {!collapsed ? (
          <>
            <button
              type="button"
              className="mb-member-compact"
              onClick={onOpenMembership}
              title="查看工作区额度与管理员配置的模型预设"
            >
              <span className="mb-member-compact-copy">
                <strong>工作区账户</strong>
                <small>额度与模型预设</small>
              </span>
              <span className="mb-pill is-accent">多模型</span>
            </button>

            <button
              type="button"
              className="mb-assist-trigger"
              onClick={onOpenEngineerAssist}
            >
              <UserIcon />
              <span>呼叫工程师协助编标</span>
            </button>
          </>
        ) : (
          <>
            {wrapTooltip(
              '账户额度与模型预设',
              <button
                type="button"
                className="mb-nav-item"
                onClick={onOpenMembership}
                aria-label="账户额度与模型预设"
              >
                <span className="mb-nav-icon" aria-hidden="true">
                  <SparkleIcon />
                </span>
              </button>,
            )}
            {wrapTooltip(
              '工程师协助编标',
              <button
                type="button"
                className="mb-nav-item"
                onClick={onOpenEngineerAssist}
                aria-label="工程师协助编标"
              >
                <span className="mb-nav-icon" aria-hidden="true">
                  <UserIcon />
                </span>
              </button>,
            )}
          </>
        )}

        <div className="mb-footer-actions">
          {collapsed
            ? wrapTooltip(
                '使用说明',
                <button type="button" className="mb-footer-btn" onClick={() => setGuideOpen(true)} aria-label="使用说明">
                  <HelpIcon />
                </button>,
              )
            : (
              <button type="button" className="mb-footer-btn" onClick={() => setGuideOpen(true)}>
                <HelpIcon />
                <span>说明</span>
              </button>
            )}

          {canManageWorkspace
            ? (collapsed
                ? wrapTooltip(
                    '系统设置',
                    <button
                      type="button"
                      className={`mb-footer-btn${activeSection === 'settings' ? ' is-active' : ''}`}
                      onClick={() => onSectionChange('settings')}
                      aria-label="系统设置"
                    >
                      <GearIcon />
                    </button>,
                  )
                : (
                  <button
                    type="button"
                    className={`mb-footer-btn${activeSection === 'settings' ? ' is-active' : ''}`}
                    onClick={() => onSectionChange('settings')}
                  >
                    <GearIcon />
                    <span>设置</span>
                  </button>
                ))
            : null}

          {web && !canManageWorkspace && !isDemoAuthBypass()
            ? (collapsed
                ? wrapTooltip(
                    '退出登录',
                    <button
                      type="button"
                      className="mb-footer-btn"
                      disabled={signingOut}
                      onClick={() => void signOut()}
                      aria-label="退出登录"
                    >
                      <ExitIcon />
                    </button>,
                  )
                : (
                  <button
                    type="button"
                    className="mb-footer-btn"
                    disabled={signingOut}
                    onClick={() => void signOut()}
                  >
                    <ExitIcon />
                    <span>{signingOut ? '退出中' : '退出'}</span>
                  </button>
                ))
            : null}
        </div>
      </div>

      <AppDialog
        open={guideOpen}
        onOpenChange={setGuideOpen}
        kicker="MiloBid 使用说明"
        title="从项目底料到标书交付"
        actions={
          <>
            <button
              type="button"
              className="secondary-action"
              onClick={() => {
                setGuideOpen(false);
                setDemoOpen(true);
              }}
            >
              2 分钟上手指南
            </button>
            <button type="button" className="primary-action" onClick={() => setGuideOpen(false)}>
              知道了
            </button>
          </>
        }
      >
        <div className="guide-content">
          <section>
            <h4>标书编制核心链路</h4>
            <p>在「工程项目」确认招标资料、评分办法和工程事实，再到「标书编制」生成大纲与正文，完成质检和交付。</p>
          </section>
          <section>
            <h4>智能质检与评标</h4>
            <p>
              <strong>AI 模拟评标</strong>：对照招标评分办法模拟打分，辅助多方案择优。<br />
              <strong>标书查重</strong>：检测重复段落与雷同风险。<br />
              <strong>废标项检查</strong>：逐条核验招标实质性红线条款。<br />
              <strong>暗标合规检查</strong>：匿名性与版式规则检查，支持一键自动修复。
            </p>
          </section>
          <section>
            <h4>资料与排版资产</h4>
            <p>在「文档知识库」「企业资信库」「排版模板中心」维护企业素材与明暗标版式，编标时自动引用。</p>
          </section>
          {web && !canManageWorkspace ? (
            <section>
              <p>
                <a href="?window=license" target="_blank" rel="noopener noreferrer">
                  开源许可声明
                </a>
              </p>
            </section>
          ) : null}
        </div>
      </AppDialog>

      <DemoGuideDialog
        open={demoOpen}
        onOpenChange={setDemoOpen}
        onStartNow={() => onSectionChange('technical-plan')}
      />
    </aside>
  );
}

function wrapTooltip(label: string, child: ReactElement) {
  return (
    <Tooltip.Root key={label}>
      <Tooltip.Trigger asChild>{child}</Tooltip.Trigger>
      <Tooltip.Portal>
        <Tooltip.Content className="tooltip-content" side="right" align="center" sideOffset={10}>
          {label}
          <Tooltip.Arrow className="tooltip-arrow" />
        </Tooltip.Content>
      </Tooltip.Portal>
    </Tooltip.Root>
  );
}

function GridIcon(props: SVGProps<SVGSVGElement>) {
  return (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round" {...props}>
      <rect x="3" y="3" width="7" height="7" rx="1.5" />
      <rect x="14" y="3" width="7" height="7" rx="1.5" />
      <rect x="14" y="14" width="7" height="7" rx="1.5" />
      <rect x="3" y="14" width="7" height="7" rx="1.5" />
    </svg>
  );
}

function SparkleIcon(props: SVGProps<SVGSVGElement>) {
  return (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round" {...props}>
      <path d="M12 3l1.9 5.1L19 10l-5.1 1.9L12 17l-1.9-5.1L5 10l5.1-1.9L12 3z" />
    </svg>
  );
}

function BookOpenIcon(props: SVGProps<SVGSVGElement>) {
  return (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round" {...props}>
      <path d="M4 19.5A2.5 2.5 0 0 1 6.5 17H20" />
      <path d="M6.5 2H20v20H6.5A2.5 2.5 0 0 1 4 19.5v-15A2.5 2.5 0 0 1 6.5 2z" />
    </svg>
  );
}

function ShieldIcon(props: SVGProps<SVGSVGElement>) {
  return (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round" {...props}>
      <path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z" />
    </svg>
  );
}

function LayoutIcon(props: SVGProps<SVGSVGElement>) {
  return (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round" {...props}>
      <rect x="3" y="3" width="18" height="18" rx="2" />
      <path d="M3 9h18" />
      <path d="M9 21V9" />
    </svg>
  );
}

function AwardIcon(props: SVGProps<SVGSVGElement>) {
  return (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round" {...props}>
      <circle cx="12" cy="8" r="6" />
      <path d="M15.48 12.89 17 22l-5-3-5 3 1.52-9.11" />
    </svg>
  );
}

function CopyIcon(props: SVGProps<SVGSVGElement>) {
  return (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round" {...props}>
      <rect x="9" y="9" width="13" height="13" rx="2" />
      <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
    </svg>
  );
}

function AlertIcon(props: SVGProps<SVGSVGElement>) {
  return (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round" {...props}>
      <circle cx="12" cy="12" r="10" />
      <line x1="12" y1="8" x2="12" y2="12" />
      <line x1="12" y1="16" x2="12.01" y2="16" />
    </svg>
  );
}

function EyeOffIcon(props: SVGProps<SVGSVGElement>) {
  return (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round" {...props}>
      <path d="M17.94 17.94A10.07 10.07 0 0 1 12 20c-7 0-11-8-11-8a18.45 18.45 0 0 1 5.06-5.94" />
      <path d="M9.9 4.24A9.12 9.12 0 0 1 12 4c7 0 11 8 11 8a18.5 18.5 0 0 1-2.16 3.19" />
      <line x1="1" y1="1" x2="23" y2="23" />
    </svg>
  );
}

function FileIcon(props: SVGProps<SVGSVGElement>) {
  return (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round" {...props}>
      <path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z" />
      <polyline points="14 2 14 8 20 8" />
    </svg>
  );
}

function PluginIcon(props: SVGProps<SVGSVGElement>) {
  return (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round" {...props}>
      <path d="M8 3v5" />
      <path d="M16 3v5" />
      <path d="M6 8h12v2a6 6 0 0 1-12 0z" />
      <path d="M12 16v5" />
    </svg>
  );
}

function FlaskIcon(props: SVGProps<SVGSVGElement>) {
  return (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round" {...props}>
      <path d="M9 3h6" />
      <path d="M10 3v5.5L5.8 16c-.85 1.5.24 3.5 1.96 3.5h8.48c1.72 0 2.81-2 1.96-3.5L14 8.5V3" />
    </svg>
  );
}

function UserIcon(props: SVGProps<SVGSVGElement>) {
  return (
    <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" {...props}>
      <path d="M20 21v-2a4 4 0 0 0-4-4H8a4 4 0 0 0-4 4v2" />
      <circle cx="12" cy="7" r="4" />
    </svg>
  );
}

function HelpIcon(props: SVGProps<SVGSVGElement>) {
  return (
    <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" {...props}>
      <circle cx="12" cy="12" r="10" />
      <path d="M9.09 9a3 3 0 0 1 5.83 1c0 2-3 3-3 3" />
      <line x1="12" y1="17" x2="12.01" y2="17" />
    </svg>
  );
}

function GearIcon(props: SVGProps<SVGSVGElement>) {
  return (
    <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" {...props}>
      <circle cx="12" cy="12" r="3" />
      <path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9c.26.6.85 1 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z" />
    </svg>
  );
}

function ChevronIcon(props: SVGProps<SVGSVGElement>) {
  return (
    <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" {...props}>
      <path d="m15 18-6-6 6-6" />
    </svg>
  );
}

export default Sidebar;
