/**
 * milobid Web 版登录页（方案三：清透现代蓝灰分栏设计）。
 * 只在 Web 模式下渲染，由 AuthGate 控制是否显示。
 */
import { useEffect, useState, type FormEvent } from 'react';
import { clearProject, setTokens } from '../../shared/bridge/web';
import type { WebSessionUser } from '../../shared/bridge/webSession';
import milobidLogoUrl from '../../../assets/brand/milobid-logo.png';

interface LoginPageProps {
  onSuccess: (user: WebSessionUser) => void;
}

const API_BASE = import.meta.env.VITE_API_BASE || '/api';

interface BootstrapInfo {
  tenantId: string;
  tenantName: string;
  multiTenant: boolean;
  appName: string;
}

export default function LoginPage({ onSuccess }: LoginPageProps) {
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [tenantId, setTenantId] = useState(localStorage.getItem('yb_tenant_id') || '');
  const [bootstrap, setBootstrap] = useState<BootstrapInfo | null>(null);
  const [showAdvanced, setShowAdvanced] = useState(false);
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(false);

  useEffect(() => {
    let cancelled = false;
    fetch(`${API_BASE}/public/bootstrap`)
      .then((res) => res.json())
      .then((body) => {
        if (cancelled || !body?.ok) return;
        const info = body.data as BootstrapInfo;
        setBootstrap(info);
        if (info.tenantId) setTenantId(info.tenantId);
        if (info.multiTenant) setShowAdvanced(true);
      })
      .catch(() => {
        // 拉取失败不阻塞登录
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError('');
    setLoading(true);

    try {
      const res = await fetch(`${API_BASE}/auth/login`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ email, password, tenantId: tenantId || undefined }),
      });

      const body = await res.json().catch(() => null);

      if (!res.ok || !body?.ok) {
        setError(body?.error?.message || `登录失败（HTTP ${res.status}）`);
        return;
      }

      const { accessToken, refreshToken, user } = body.data;
      clearProject();
      localStorage.setItem('yb_tenant_id', user.tenantId);
      localStorage.setItem('yb_user', JSON.stringify(user));
      setTokens(accessToken, refreshToken);

      onSuccess(user);
    } catch (e) {
      setError(e instanceof Error ? e.message : '网络连接失败');
    } finally {
      setLoading(false);
    }
  };

  return (
    <div className="yb-login-page">
      <div className="yb-login-hero">
        <div className="yb-login-hero-brand">
          <img src={milobidLogoUrl} alt="MiloBid" className="yb-login-logo" />
        </div>

        <div className="yb-login-hero-copy">
          <h1>
            以智能构建专业，
            <br />
            以秩序驾驭复杂
          </h1>
          <p>
            MiloBid AI 标书制作平台——围绕需求解析、知识匹配、内容生成与质量校验四大协同模块，高效交付专业、规范、可投标的标书成果。
          </p>

          <div className="yb-login-features">
            <div className="yb-login-feature-item">
              <span className="yb-login-feature-icon" aria-hidden="true">
                <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.4" strokeLinecap="round" strokeLinejoin="round">
                  <polyline points="20 6 9 17 4 12" />
                </svg>
              </span>
              <div>
                <strong>需求解析 · 知识匹配</strong>
                <span>精准提炼招标评分要点与废标红线，智能匹配项目与企业知识资产</span>
              </div>
            </div>

            <div className="yb-login-feature-item">
              <span className="yb-login-feature-icon" aria-hidden="true">
                <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.4" strokeLinecap="round" strokeLinejoin="round">
                  <polyline points="20 6 9 17 4 12" />
                </svg>
              </span>
              <div>
                <strong>内容生成 · 质量校验</strong>
                <span>自动适配明标与暗标规范，全文工期/规模一致性风控与 AI 模拟评标择优</span>
              </div>
            </div>

            <div className="yb-login-feature-item">
              <span className="yb-login-feature-icon" aria-hidden="true">
                <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.4" strokeLinecap="round" strokeLinejoin="round">
                  <polyline points="20 6 9 17 4 12" />
                </svg>
              </span>
              <div>
                <strong>多模型灵活切换 + 工程师协同交付</strong>
                <span>支持按需切换管理员配置的多种 AI 模型预设，随时呼叫专业工程师把关</span>
              </div>
            </div>
          </div>
        </div>

        <div className="yb-login-hero-footer">© 2026 MiloBid · AI 标书制作平台</div>
      </div>

      <div className="yb-login-panel">
        <form className="yb-login-card" onSubmit={(e) => void submit(e)}>
          <div className="yb-login-mobile-logo">
            <img src={milobidLogoUrl} alt="MiloBid" />
          </div>

          <div className="yb-login-head">
            <h2>登录 {bootstrap?.appName && bootstrap.appName !== '标书工作台' ? bootstrap.appName : 'MiloBid'}</h2>
            <p>
              {bootstrap?.multiTenant
                ? '输入账号进入您的 MiloBid AI 标书制作平台'
                : `登录 ${bootstrap?.tenantName ? `${bootstrap.tenantName} ` : ''}工作区，开启智能编标`}
            </p>
          </div>

          <label className="yb-login-field">
            <span>邮箱 / 账号</span>
            <input
              type="text"
              value={email}
              onChange={(e) => setEmail(e.target.value)}
              placeholder="请输入登录邮箱"
              autoComplete="username"
              required
            />
          </label>

          <label className="yb-login-field">
            <span>登录密码</span>
            <input
              type="password"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              placeholder="请输入密码"
              autoComplete="current-password"
              required
            />
          </label>

          {showAdvanced ? (
            <label className="yb-login-field">
              <span>工作区标识（租户 ID）</span>
              <input
                type="text"
                value={tenantId}
                onChange={(e) => setTenantId(e.target.value)}
                placeholder="默认工作区可留空"
              />
            </label>
          ) : (
            <button
              type="button"
              className="yb-login-link"
              onClick={() => setShowAdvanced(true)}
            >
              切换其他工作区
            </button>
          )}

          {error ? <div className="yb-login-error" role="alert">{error}</div> : null}

          <button type="submit" className="yb-login-submit" disabled={loading}>
            {loading ? '正在登录...' : '进入工作台'}
          </button>

          <div className="yb-login-footnote">
            账号由平台管理员统一开通 · 试用或协助请联系 MiloBid 项目顾问
          </div>
        </form>
      </div>
    </div>
  );
}
