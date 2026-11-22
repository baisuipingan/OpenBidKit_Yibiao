import { json, methodNotAllowed } from '../http.js';

// 客户端更新分发：从 R2 的 release/ 前缀读取 electron-updater 清单（latest.yml / latest-mac.yml）、
// 自定义版本清单（latest.json）和安装包本体，支持 Range 以便断点续传和差分更新。
const RELEASE_PREFIX = 'release/';

const CONTENT_TYPES = {
  yml: 'text/yaml; charset=utf-8',
  json: 'application/json; charset=utf-8',
  exe: 'application/octet-stream',
  msi: 'application/octet-stream',
  dmg: 'application/octet-stream',
  zip: 'application/zip',
  blockmap: 'application/octet-stream',
};

function contentTypeFor(name) {
  const ext = String(name.split('.').pop() || '').toLowerCase();
  return CONTENT_TYPES[ext] || 'application/octet-stream';
}

/** 解析单段 Range 头，返回 R2 需要的 offset/length；无法解析时返回 null 走整文件返回。 */
function parseRange(header, size) {
  if (!header) return null;
  const match = /^bytes=(\d*)-(\d*)$/.exec(header.trim());
  if (!match) return null;
  const [, startText, endText] = match;
  if (!startText && !endText) return null;

  if (!startText) {
    const suffix = Number(endText);
    if (!Number.isFinite(suffix) || suffix <= 0) return null;
    const length = Math.min(suffix, size);
    return { offset: size - length, length };
  }

  const start = Number(startText);
  if (!Number.isFinite(start) || start >= size) return null;
  const end = endText ? Number(endText) : size - 1;
  if (!Number.isFinite(end) || end < start) return null;
  return { offset: start, length: Math.min(end, size - 1) - start + 1 };
}

export async function handleRelease(request, env, url) {
  if (request.method !== 'GET' && request.method !== 'HEAD') {
    return methodNotAllowed();
  }

  const name = decodeURIComponent(url.pathname.slice(RELEASE_PREFIX.length + 1));
  // 只允许单层文件名，挡住目录穿越。
  if (!name || name.includes('/') || name.includes('..') || name.startsWith('.')) {
    return json({ code: 400, message: 'invalid path' }, { status: 400 });
  }

  const key = `${RELEASE_PREFIX}${name}`;
  const head = await env.RESOURCE_BUCKET.head(key);
  if (!head) {
    return json({ code: 404, message: 'not found' }, { status: 404 });
  }

  const size = head.size;
  const rangeHeader = request.headers.get('range');
  const range = rangeHeader ? parseRange(rangeHeader, size) : null;

  const headers = new Headers();
  headers.set('Content-Type', contentTypeFor(name));
  headers.set('Accept-Ranges', 'bytes');
  headers.set('ETag', head.httpEtag);
  // 清单必须实时，安装包按文件名（含版本号）永久缓存。
  headers.set('Cache-Control', /\.(yml|json)$/i.test(name) ? 'no-cache' : 'public, max-age=31536000, immutable');

  if (request.method === 'HEAD') {
    headers.set('Content-Length', String(size));
    return new Response(null, { status: 200, headers });
  }

  const object = await env.RESOURCE_BUCKET.get(key, range ? { range } : undefined);
  if (!object) {
    return json({ code: 404, message: 'not found' }, { status: 404 });
  }

  if (range) {
    headers.set('Content-Range', `bytes ${range.offset}-${range.offset + range.length - 1}/${size}`);
    headers.set('Content-Length', String(range.length));
    return new Response(object.body, { status: 206, headers });
  }

  headers.set('Content-Length', String(size));
  return new Response(object.body, { status: 200, headers });
}
