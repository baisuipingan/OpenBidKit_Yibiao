import { useEffect, useState, type ReactNode } from 'react';
import {
  clearProject,
  clearTokens,
  loadWebSession,
  setDemoAuthBypass,
  setUnauthorizedHandler,
  watchWebSession,
} from '../../shared/bridge/web';
import { WebSessionContext, type WebSessionUser } from '../../shared/bridge/webSession';
import LoginPage from './LoginPage';

const API_BASE = import.meta.env.VITE_API_BASE || '/api';

type SessionState = { status: 'checking' | 'need-login' | 'unavailable' } | { status: 'ready'; user: WebSessionUser };

export default function AuthGate({ children }: { children: ReactNode }) {
  const [session, setSession] = useState<SessionState>({ status: 'checking' });
  const [attempt, setAttempt] = useState(0);
  const web = window.milobid.platform === 'web';

  useEffect(() => {
    if (!web) return;
    const stopWatching = watchWebSession();
    const controller = new AbortController();
    const { signal } = controller;
    const requireLogin = () => {
      clearTokens();
      clearProject();
      setSession({ status: 'need-login' });
    };
    setUnauthorizedHandler(requireLogin);

    void (async () => {
      let demo = false;
      try {
        const response = await fetch(`${API_BASE}/public/bootstrap`, { signal });
        const result = await response.json();
        demo = result?.ok === true && result.data?.demoAuthBypass === true;
      } catch {
        if (signal.aborted) return;
      }
      setDemoAuthBypass(demo);
      try {
        const user = await loadWebSession(signal);
        if (signal.aborted) return;
        if (user) setSession({ status: 'ready', user });
        else requireLogin();
      } catch {
        if (!signal.aborted) setSession({ status: 'unavailable' });
      }
    })();

    return () => {
      stopWatching();
      controller.abort();
      setUnauthorizedHandler(null);
    };
  }, [attempt, web]);

  if (!web) return <>{children}</>;
  if (session.status === 'ready') {
    return <WebSessionContext.Provider value={session.user}>{children}</WebSessionContext.Provider>;
  }
  if (session.status === 'need-login') {
    return <LoginPage onSuccess={() => window.location.reload()} />;
  }
  return (
    <div className="yb-login-page">
      {session.status === 'checking' ? <div className="yb-login-loading" role="status">正在校验登录状态…</div> : (
        <div className="yb-login-card">
          <p role="alert">暂时无法校验登录状态，请检查网络后重试。</p>
          <button className="yb-login-submit" type="button" onClick={() => {
            setSession({ status: 'checking' });
            setAttempt((current) => current + 1);
          }}>重试</button>
        </div>
      )}
    </div>
  );
}
