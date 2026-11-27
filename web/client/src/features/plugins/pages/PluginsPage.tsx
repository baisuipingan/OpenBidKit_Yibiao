import * as Dialog from '@radix-ui/react-dialog';
import { useEffect, useState, type ReactNode } from 'react';
import { AppDialog, EmptyState, useToast } from '../../../shared/ui';
import type { AvailablePlugin } from '../../../shared/types/ipc';
import type { WebPetChange, WebPetSettings } from '../../../shared/bridge/web';
import { loadPublicPlugins } from '../pluginMarket';
import { changeWebPet, openWebPet, refreshWebPet, useWebPetState, WEB_PET_ID } from '../webPetState';
import appIcon from '../../../../assets/icon_64.png';

const downloadCountFormatter = new Intl.NumberFormat('zh-CN');

/** 将 Electron IPC 错误转换为明确的插件操作提示 */
function formatPluginOperationError(action: string, error: unknown) {
  const rawMessage = error instanceof Error ? error.message : String(error || '未知错误');
  const message = rawMessage.replace(/^Error invoking remote method '[^']+': Error:\s*/, '');
  return `${action}失败：${message}`;
}

type PluginCardInfo = Pick<AvailablePlugin, 'name' | 'description' | 'author' | 'version' | 'tags' | 'iconUrl'>;

function PluginCard({ plugin, status, children }: { plugin: PluginCardInfo; status: ReactNode; children: ReactNode }) {
  const [failedIconUrl, setFailedIconUrl] = useState('');

  return (
    <article className="plugin-card">
      <div className="plugin-card-head">
        {plugin.iconUrl && plugin.iconUrl !== failedIconUrl ? (
          <img className="plugin-card-icon" src={plugin.iconUrl} alt="" loading="lazy" referrerPolicy="no-referrer"
            onError={(event) => setFailedIconUrl(event.currentTarget.getAttribute('src') ?? '')} />
        ) : (
          <span className="plugin-card-icon is-placeholder" aria-hidden="true">📦</span>
        )}
        <div className="plugin-card-title">
          <strong>{plugin.name}</strong>
          <small>{plugin.author || '未知作者'}{plugin.version && ` · v${plugin.version}`}</small>
          {plugin.tags.length > 0 && (
            <div className="plugin-card-tags">
              {plugin.tags.slice(0, 3).map((tag) => <span key={tag}>{tag}</span>)}
            </div>
          )}
        </div>
      </div>

      <p className="plugin-card-description">{plugin.description || '暂无插件描述。'}</p>
      <div className="plugin-card-footer">
        <div className="plugin-card-status">{status}</div>
        <div className="plugin-card-actions">{children}</div>
      </div>
    </article>
  );
}

const webPetCard: PluginCardInfo = {
  name: '易标桌宠',
  description: '在浮动面板查看当前项目的任务进度，并打开投标或可研工作台。',
  author: 'Web 工作台',
  version: '',
  tags: [],
  iconUrl: appIcon,
};

function WebPetCard() {
  const pet = useWebPetState();
  const { showToast } = useToast();
  const [dialog, setDialog] = useState<'configure' | 'uninstall' | null>(null);
  const [placement, setPlacement] = useState<WebPetSettings['placement']>('right');
  const [busy, setBusy] = useState(false);

  async function apply(change: WebPetChange) {
    setBusy(true);
    try {
      await changeWebPet(change);
      setDialog(null);
    } catch (error) {
      showToast(error instanceof Error ? error.message : '无法保存桌宠设置', 'error');
    } finally {
      setBusy(false);
    }
  }

  const status = pet.error ? '读取失败' : !pet.ready ? '正在读取' : pet.enabled ? '已启用' : pet.installed ? '已停用' : '未安装';
  return (
    <>
      <PluginCard plugin={webPetCard} status={
        <span className={`plugin-status-pill${pet.enabled ? ' is-enabled' : ''}`}>{status}</span>
      }>
        {pet.error ? (
          <button type="button" className="secondary-action" onClick={() => void refreshWebPet()}>重试</button>
        ) : pet.ready && (
          pet.installed ? (
            <>
              {pet.enabled && <button type="button" className="primary-action" onClick={openWebPet}>打开桌宠</button>}
              <button type="button" className={pet.enabled ? 'secondary-action' : 'primary-action'} disabled={busy}
                onClick={() => void apply({ action: pet.enabled ? 'disable' : 'enable' })}
              >{pet.enabled ? '停用' : '启用'}</button>
              <button type="button" className="secondary-action" disabled={busy} onClick={() => {
                setPlacement(pet.placement);
                setDialog('configure');
              }}>配置</button>
              <button type="button" className="danger-action" disabled={busy} onClick={() => setDialog('uninstall')}>卸载</button>
            </>
          ) : (
            <button type="button" className="primary-action" disabled={busy} onClick={() => void apply({ action: 'install' })}>
              {busy ? '正在安装' : '安装'}
            </button>
          )
        )}
      </PluginCard>
      <AppDialog
        open={dialog === 'configure'}
        title="桌宠设置"
        onOpenChange={(open) => { if (!open && !busy) setDialog(null); }}
        preventClose={busy}
        actions={
          <>
            <button type="button" className="secondary-action" disabled={busy} onClick={() => setDialog(null)}>取消</button>
            <button type="button" className="primary-action" disabled={busy} onClick={() => void apply({ action: 'configure', placement })}>保存</button>
          </>
        }
      >
        <label className="field">
          <span>停靠位置</span>
          <select value={placement} onChange={(event) => setPlacement(event.target.value === 'left' ? 'left' : 'right')} disabled={busy}>
            <option value="left">左侧</option>
            <option value="right">右侧</option>
          </select>
        </label>
      </AppDialog>
      <AppDialog
        open={dialog === 'uninstall'}
        title="卸载易标桌宠"
        description="卸载后将移除浮动面板和桌宠设置。"
        onOpenChange={(open) => { if (!open && !busy) setDialog(null); }}
        preventClose={busy}
        actions={
          <>
            <button type="button" className="secondary-action" disabled={busy} onClick={() => setDialog(null)}>取消</button>
            <button type="button" className="danger-action" disabled={busy} onClick={() => void apply({ action: 'uninstall' })}>确认卸载</button>
          </>
        }
      />
    </>
  );
}

function WebPluginMarket({ onOpenWorkbench }: { onOpenWorkbench: () => void }) {
  const [plugins, setPlugins] = useState<AvailablePlugin[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [refresh, setRefresh] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    setLoading(true);
    setError('');
    void loadPublicPlugins(AbortSignal.any([controller.signal, AbortSignal.timeout(12_000)]))
      .then((items) => {
        if (!controller.signal.aborted) setPlugins(items);
      })
      .catch(() => {
        if (!controller.signal.aborted) setError('暂时无法读取插件市场，请刷新重试。');
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false);
      });
    return () => controller.abort();
  }, [refresh]);

  return (
    <div className="plugins-page">
      <section className="plugins-panel" aria-label="插件市场">
        <div className="plugins-head">
          <div className="plugins-head-copy">
            <h2>插件市场</h2>
            <p>可在浏览器安装易标桌宠。下方同时列出市场中的桌面插件。</p>
          </div>
          <div className="plugins-head-actions">
            <button type="button" className="primary-action" onClick={onOpenWorkbench}>打开投标工作台</button>
            <button type="button" className="secondary-action" onClick={() => setRefresh((count) => count + 1)} disabled={loading}>
              {loading ? '正在刷新' : '刷新市场'}
            </button>
          </div>
        </div>

        <div className="plugins-list">
          <div className="plugins-grid" aria-label="网页插件">
            <WebPetCard />
          </div>
          {error && (
            <div role="alert">
              <EmptyState title="插件市场加载失败" tone="error" hint={error} />
            </div>
          )}
          {!plugins.length && loading && <EmptyState title="正在读取插件" />}
          {!plugins.length && !loading && !error && <EmptyState title="暂无公开插件" />}
          {plugins.length > 0 && (
            <div className="plugins-grid" aria-label="桌面插件">
              {plugins.map((plugin) => (
                <PluginCard key={plugin.id} plugin={plugin.id === WEB_PET_ID ? { ...plugin, name: `${plugin.name}（桌面版）` } : plugin}
                  status={<span className="plugin-status-pill">桌面客户端</span>}>
                  {plugin.repository && (
                    <button type="button" className="secondary-action" aria-label={`查看 ${plugin.name} 仓库`} onClick={() => void window.yibiao.openExternal(plugin.repository)}>
                      查看仓库
                    </button>
                  )}
                  {plugin.releaseUrl && (
                    <button type="button" className="secondary-action" aria-label={`下载 ${plugin.name} 桌面安装包`} onClick={() => void window.yibiao.openExternal(plugin.releaseUrl)}>
                      下载桌面安装包
                    </button>
                  )}
                </PluginCard>
              ))}
            </div>
          )}
        </div>
      </section>
    </div>
  );
}

function DesktopPluginsPage() {
  const [plugins, setPlugins] = useState<AvailablePlugin[]>([]);
  const [loading, setLoading] = useState(false);
  const [operatingPluginId, setOperatingPluginId] = useState<string | null>(null);
  const [uninstallTarget, setUninstallTarget] = useState<AvailablePlugin | null>(null);
  const [errorDialogPlugin, setErrorDialogPlugin] = useState<AvailablePlugin | null>(null);
  const { showToast, dismissToast } = useToast();
  const controlsDisabled = loading || operatingPluginId !== null;

  useEffect(() => {
    void loadPlugins();

    // 监听页面可见性变化，切换回来时刷新插件列表
    const handleVisibilityChange = () => {
      if (!document.hidden) {
        void loadPlugins();
      }
    };

    document.addEventListener('visibilitychange', handleVisibilityChange);
    window.addEventListener('yibiao:plugins-changed', loadPlugins);

    return () => {
      document.removeEventListener('visibilitychange', handleVisibilityChange);
      window.removeEventListener('yibiao:plugins-changed', loadPlugins);
    };
  }, []);

  const loadPlugins = async () => {
    try {
      setLoading(true);
      const availablePlugins = await window.yibiao?.plugins?.getAvailablePlugins();
      setPlugins(availablePlugins || []);
    } catch (error) {
      showToast(error instanceof Error ? error.message : '加载插件列表失败', 'error');
    } finally {
      setLoading(false);
    }
  };

  const handleInstall = async (pluginId: string) => {
    setOperatingPluginId(pluginId);
    try {
      showToast('正在安装插件...', 'info');
      await window.yibiao?.plugins?.install(pluginId);
      showToast('插件安装成功', 'success');
      await loadPlugins();
    } catch (error) {
      showToast(error instanceof Error ? error.message : '安装失败', 'error');
      await loadPlugins();
    } finally {
      setOperatingPluginId(null);
    }
  };

  const handleUninstall = async (pluginId: string) => {
    setOperatingPluginId(pluginId);
    try {
      await window.yibiao?.plugins?.uninstall(pluginId);
      showToast('插件已卸载', 'success');
      await loadPlugins();
    } catch (error) {
      showToast(error instanceof Error ? error.message : '卸载失败', 'error');
      await loadPlugins();
    } finally {
      setOperatingPluginId(null);
    }
  };

  const handleEnable = async (pluginId: string) => {
    setOperatingPluginId(pluginId);
    try {
      await window.yibiao?.plugins?.enable(pluginId);
      showToast('插件已启用', 'success');
      await loadPlugins();
    } catch (error) {
      showToast(formatPluginOperationError('启用', error), 'error');
    } finally {
      setOperatingPluginId(null);
    }
  };

  const handleDisable = async (pluginId: string) => {
    setOperatingPluginId(pluginId);
    try {
      await window.yibiao?.plugins?.disable(pluginId);
      showToast('插件已禁用', 'success');
      await loadPlugins();
    } catch (error) {
      showToast(error instanceof Error ? error.message : '禁用失败', 'error');
    } finally {
      setOperatingPluginId(null);
    }
  };

  const handleUpdate = async (pluginId: string) => {
    setOperatingPluginId(pluginId);
    const toastId = showToast('正在更新插件...', 'info', { persistent: true });

    try {
      await window.yibiao?.plugins?.update(pluginId);
      dismissToast(toastId);
      showToast('插件更新成功', 'success');
      await loadPlugins();
    } catch (error) {
      dismissToast(toastId);
      showToast(formatPluginOperationError('更新', error), 'error');
      await loadPlugins();
    } finally {
      setOperatingPluginId(null);
    }
  };

  const handleOpenConfig = async (pluginId: string) => {
    try {
      await window.yibiao?.plugins?.openConfig(pluginId);
    } catch (error) {
      showToast(error instanceof Error ? error.message : '打开配置失败', 'error');
    }
  };

  const clearUpdateFailedState = async (pluginId: string) => {
    try {
      await window.yibiao?.plugins?.clearUpdateFailedState(pluginId);
      await loadPlugins();
    } catch (error) {
      showToast(error instanceof Error ? error.message : '清除失败', 'error');
    }
  };

  // 从本地 ZIP 安装插件，同 ID 时覆盖升级
  const handleOfflineInstall = async () => {
    setLoading(true);
    try {
      const result = await window.yibiao?.plugins?.installOffline();
      if (!result || result.canceled) return;

      await loadPlugins();
      showToast(
        result.updated
          ? `插件“${result.name}”已覆盖升级至 v${result.version}`
          : `插件“${result.name}”已离线安装`,
        'success',
      );
    } catch (error) {
      showToast(error instanceof Error ? error.message : '离线安装失败', 'error');
    } finally {
      setLoading(false);
    }
  };
  const handleRefresh = async () => {
    setLoading(true);
    try {
      await window.yibiao?.plugins?.refreshMarket();
      await loadPlugins();
      showToast('插件市场已刷新', 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '刷新失败', 'error');
    } finally {
      setLoading(false);
    }
  };

  const confirmUninstall = async () => {
    if (!uninstallTarget) return;
    const pluginId = uninstallTarget.id;
    setUninstallTarget(null);
    await handleUninstall(pluginId);
  };

  return (
    <div className="plugins-page">
      <section className="plugins-panel" aria-label="插件管理">
        <div className="plugins-head">
          <div className="plugins-head-copy">
            <span className="section-kicker">插件管理</span>
            <h2>插件市场</h2>
            <p>安装和管理插件，按需扩展软件功能。</p>
          </div>
          <div className="plugins-head-actions">
            <button type="button" className="primary-action" onClick={handleOfflineInstall} disabled={controlsDisabled}>
              离线安装
            </button>
            <button type="button" className="secondary-action" onClick={handleRefresh} disabled={controlsDisabled}>
              刷新市场
            </button>
          </div>
        </div>

        <div className="plugins-list">
          {loading && plugins.length === 0 ? (
            <EmptyState title="正在读取插件" hint="请稍候..." />
          ) : plugins.length === 0 ? (
            <EmptyState title="暂无可用插件" hint="插件市场正在建设中，稍后再来看看。" />
          ) : (
            <div className="plugins-grid">
              {plugins.map((plugin) => {
                const busy = operatingPluginId === plugin.id;
                return (
                  <PluginCard key={plugin.id} plugin={plugin} status={
                    plugin.updating ? (
                      <span className="plugin-status-pill is-updating">更新中...</span>
                    ) : plugin.updateFailed ? (
                      <span className="plugin-status-pill is-error">更新失败</span>
                    ) : plugin.installed ? (
                      <>
                        <span className="plugin-status-pill is-installed">已安装 v{plugin.installedVersion}</span>
                        {plugin.enabled ? <span className="plugin-status-pill is-enabled">已启用</span> : null}
                        {plugin.hasUpdate ? <span className="plugin-status-pill is-update">可更新</span> : null}
                      </>
                    ) : (
                      <span className="plugin-status-pill">下载 {downloadCountFormatter.format(plugin.downloadCount)} 次</span>
                    )
                  }>
                    {plugin.updating ? (
                      <button type="button" className="secondary-action" disabled>
                        更新中
                      </button>
                    ) : plugin.updateFailed ? (
                      <>
                        <button
                          type="button"
                          className="primary-action"
                          onClick={() => handleInstall(plugin.id)}
                          disabled={controlsDisabled}
                        >
                          重新安装
                        </button>
                        <button
                          type="button"
                          className="secondary-action"
                          onClick={() => setErrorDialogPlugin(plugin)}
                          disabled={controlsDisabled}
                        >
                          查看错误
                        </button>
                        <button
                          type="button"
                          className="secondary-action"
                          onClick={() => clearUpdateFailedState(plugin.id)}
                          disabled={controlsDisabled}
                        >
                          忽略
                        </button>
                      </>
                    ) : !plugin.installed ? (
                      <button type="button" className="primary-action" onClick={() => handleInstall(plugin.id)} disabled={controlsDisabled}>
                        {busy ? '安装中' : '安装'}
                      </button>
                    ) : (
                      <>
                        {plugin.enabled ? (
                          <button type="button" className="secondary-action" onClick={() => handleDisable(plugin.id)} disabled={controlsDisabled}>
                            禁用
                          </button>
                        ) : (
                          <button type="button" className="primary-action" onClick={() => handleEnable(plugin.id)} disabled={controlsDisabled}>
                            启用
                          </button>
                        )}
                        {plugin.hasUpdate ? (
                          <button type="button" className="secondary-action" onClick={() => handleUpdate(plugin.id)} disabled={controlsDisabled}>
                            更新
                          </button>
                        ) : null}
                        {plugin.hasConfig ? (
                          <button type="button" className="secondary-action" onClick={() => handleOpenConfig(plugin.id)} disabled={controlsDisabled}>
                            配置
                          </button>
                        ) : null}
                        <button type="button" className="danger-action" onClick={() => setUninstallTarget(plugin)} disabled={controlsDisabled}>
                          卸载
                        </button>
                      </>
                    )}
                  </PluginCard>
                );
              })}
            </div>
          )}
        </div>
      </section>

      <Dialog.Root open={Boolean(uninstallTarget)} onOpenChange={(open) => !open && setUninstallTarget(null)}>
        <Dialog.Portal>
          <Dialog.Overlay className="content-regenerate-modal" />
          <Dialog.Content className="plugin-uninstall-dialog">
            <Dialog.Title>卸载插件</Dialog.Title>
            <Dialog.Description>
              确定卸载"{uninstallTarget?.name || '该插件'}"吗？卸载后其配置和本地文件都会被删除。
            </Dialog.Description>
            <div className="plugin-uninstall-actions">
              <Dialog.Close className="secondary-action" type="button">取消</Dialog.Close>
              <button type="button" className="danger-action" onClick={() => void confirmUninstall()}>确认卸载</button>
            </div>
          </Dialog.Content>
        </Dialog.Portal>
      </Dialog.Root>

      <Dialog.Root open={Boolean(errorDialogPlugin)} onOpenChange={(open) => !open && setErrorDialogPlugin(null)}>
        <Dialog.Portal>
          <Dialog.Overlay className="content-regenerate-modal" />
          <Dialog.Content className="plugin-uninstall-dialog">
            <Dialog.Title>更新失败详情</Dialog.Title>
            <Dialog.Description>
              插件"{errorDialogPlugin?.name || ''}"更新失败。
            </Dialog.Description>
            {errorDialogPlugin?.updateFailed && (
              <div style={{ marginTop: '16px', padding: '12px', background: '#f5f5f5', borderRadius: '4px' }}>
                <div><strong>失败阶段：</strong>{errorDialogPlugin.updateFailed.stage}</div>
                <div style={{ marginTop: '8px' }}><strong>错误信息：</strong></div>
                <div style={{ marginTop: '4px', color: '#666', fontSize: '14px', wordBreak: 'break-word' }}>
                  {errorDialogPlugin.updateFailed.message}
                </div>
              </div>
            )}
            <div className="plugin-uninstall-actions">
              <Dialog.Close className="secondary-action" type="button">关闭</Dialog.Close>
              <button
                type="button"
                className="primary-action"
                onClick={() => {
                  const pluginId = errorDialogPlugin!.id;
                  setErrorDialogPlugin(null);
                  void handleInstall(pluginId);
                }}
              >
                重新安装
              </button>
            </div>
          </Dialog.Content>
        </Dialog.Portal>
      </Dialog.Root>
    </div>
  );
}

export default function PluginsPage({ onOpenWorkbench }: { onOpenWorkbench: () => void }) {
  return window.yibiao.platform === 'web'
    ? <WebPluginMarket onOpenWorkbench={onOpenWorkbench} />
    : <DesktopPluginsPage />;
}
