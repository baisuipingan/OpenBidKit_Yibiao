import type { AvailablePlugin } from '../../shared/types/ipc';

const marketUrl = import.meta.env.VITE_PLUGIN_MARKET_URL?.trim() || 'https://analytics.agnet.top/plugins';

function publicLink(value: unknown, host: string): string {
  if (typeof value !== 'string') return '';
  try {
    const url = new URL(value);
    return url.origin === `https://${host}` && !url.username && !url.password ? url.href : '';
  } catch {
    return '';
  }
}

function text(value: unknown): string {
  return typeof value === 'string' ? value.trim() : '';
}

export async function loadPublicPlugins(signal: AbortSignal): Promise<AvailablePlugin[]> {
  const response = await fetch(marketUrl, { credentials: 'omit', referrerPolicy: 'no-referrer', signal });
  if (!response.ok) throw new Error('暂时无法读取插件市场，请刷新重试');
  const catalog: { code?: unknown; plugins?: unknown } = await response.json();
  if (catalog?.code !== 0 || !Array.isArray(catalog.plugins)) {
    throw new Error('插件市场返回的数据无法读取，请刷新重试');
  }

  const plugins = new Map<string, AvailablePlugin>();
  for (const entry of catalog.plugins) {
    if (!entry || typeof entry !== 'object') continue;
    const id = text(entry.id);
    const name = text(entry.name);
    const version = text(entry.version);
    if (!id || !name || !version || plugins.has(id)) continue;
    plugins.set(id, {
      id, name, version,
      description: text(entry.description),
      author: text(entry.author),
      repository: publicLink(entry.repository, 'github.com'),
      releaseUrl: publicLink(entry.releaseUrl, 'openbidkit-oss.agnet.top'),
      tags: Array.isArray(entry.tags) ? [...new Set<string>(entry.tags.map(text).filter(Boolean))] : [],
      iconUrl: publicLink(entry.iconUrl, 'raw.githubusercontent.com'),
      downloadCount: Number.isSafeInteger(entry.downloadCount) && entry.downloadCount >= 0 ? entry.downloadCount : 0,
      installed: false,
      enabled: false,
      hasConfig: false,
    });
  }
  if (catalog.plugins.length && !plugins.size) {
    throw new Error('插件市场返回的数据无法读取，请刷新重试');
  }
  return [...plugins.values()];
}
