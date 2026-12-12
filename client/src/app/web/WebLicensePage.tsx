import WebSourceLink from '../../shared/ui/WebSourceLink';
import { ToastProvider } from '../../shared/ui/ToastProvider';

export default function WebLicensePage() {
  return (
    <ToastProvider>
      <main className="yb-login-page">
        <article className="yb-login-card guide-content">
          <section>
            <h1>开源许可</h1>
            <p>milobid 依据 <a href="https://www.gnu.org/licenses/agpl-3.0.html">AGPL-3.0</a> 发布。当前版本的对应源码包包含许可证和作者归属说明。</p>
          </section>
          <WebSourceLink />
          <a href="./">返回工作台</a>
        </article>
      </main>
    </ToastProvider>
  );
}
