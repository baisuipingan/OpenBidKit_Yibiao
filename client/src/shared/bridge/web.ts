/**
 * Web 版 bridge：把桌面版的 window.milobid 调用转成 HTTP 请求。
 *
 * 设计目标：前端 389 处调用零改动。做到这一点的关键是：
 *   1. 方法名 → kebab-case 路径，规则统一
 *   2. 用 Proxy 自动生成全部 256 个方法，不手写映射表
 *   3. 业务失败用 HTTP 200 + { ok:false } 表达，与桌面版 Promise reject 语义对齐
 *
 * 契约见 docs/web-migration/01-bridge-contract.md。
 */

/* eslint-disable @typescript-eslint/no-explicit-any */

import type { AiHttpErrorPayload, ChatCompletionRequest, JsonCompletionRequest } from '../types/ai';
import type { ClientConfig } from '../types/config';
import type { DeveloperExpansionReplaceTestPayload, DeveloperLayoutFigureRequest } from '../types/ipc';
import type { TechnicalPlanState } from '../../features/technical-plan/types';
import type { WebSessionUser } from './webSession';

const API_BASE = import.meta.env.VITE_API_BASE || '/api';

// ---------- 令牌管理 ----------

const TOKEN_KEY = 'yb_access_token';
const USER_KEY = 'yb_user';
let sessionOwner = typeof localStorage === 'undefined' ? null : localStorage.getItem(USER_KEY);
const REFRESH_KEY = 'yb_refresh_token';

export function getAccessToken(): string {
  if (sessionOwner !== localStorage.getItem(USER_KEY)) return '';
  return localStorage.getItem(TOKEN_KEY) || '';
}

/** 为服务端内联图片资源补充访问令牌，保证 <img> / SVG <image> 在鉴权开启时正常加载。 */
export function withAuthAssetUrl(url: string): string {
  const trimmed = (url || '').trim();
  if (!trimmed) return '';
  if (/^(data:|blob:|https?:)/i.test(trimmed)) return trimmed;
  const token = getAccessToken();
  const base = (import.meta as any).env?.VITE_API_BASE || '';
  const full = `${base}${trimmed.startsWith('/') ? '' : '/'}${trimmed}`;
  if (!token || /[?&]access_token=/.test(full)) return full;
  return `${full}${full.includes('?') ? '&' : '?'}access_token=${encodeURIComponent(token)}`;
}

/**
 * 演示旁路开关（由 AuthGate 根据 /public/bootstrap.demoAuthBypass 写入）。
 *
 * 打开后：
 *   - 允许无 access token 发起业务请求（服务端会注入默认管理员）
 *   - 401 不再强制跳登录页
 * 关闭后行为与正式登录一致。登录/租户代码仍保留。
 */
let demoAuthBypass = false;

export function setDemoAuthBypass(enabled: boolean) {
  demoAuthBypass = enabled;
}

export function isDemoAuthBypass(): boolean {
  return demoAuthBypass;
}

// 账号切换时重置内存中的项目、上传队列与页面状态，其他标签页同步重新校验身份。
export function startWebSession(user: WebSessionUser, access: string, refresh: string) {
  clearProject();
  localStorage.removeItem(TOKEN_KEY);
  localStorage.removeItem(REFRESH_KEY);
  sessionOwner = JSON.stringify({ id: user.id, tenantId: user.tenantId, role: user.role });
  localStorage.setItem(USER_KEY, sessionOwner);
  localStorage.removeItem('yb_tenant_id');
  setTokens(access, refresh);
}

export function watchWebSession() {
  const onStorage = (event: StorageEvent) => {
    if ((event.key === USER_KEY || event.key === null) && sessionOwner !== localStorage.getItem(USER_KEY)) {
      window.location.reload();
    }
  };
  window.addEventListener('storage', onStorage);
  return () => window.removeEventListener('storage', onStorage);
}

function setTokens(access: string, refresh: string) {
  localStorage.setItem(TOKEN_KEY, access);
  localStorage.setItem(REFRESH_KEY, refresh);

  // 关键：登录后要重建 SSE 连接。
  //
  // 为什么：AgentQuestionDialogProvider 等 Provider 在登录前就挂载了，
  // 那时没有 token，ensureEventSource 直接 return 且不会重试。
  // 结果就是登录后永远收不到推送（提问弹窗、任务进度全失效）。
  if (connectedTopics.size > 0) {
    eventSource?.close();
    eventSource = null;
    ensureEventSource();
  }
}

export function clearTokens() {
  if (sessionOwner !== localStorage.getItem(USER_KEY)) return;
  localStorage.removeItem(TOKEN_KEY);
  localStorage.removeItem(REFRESH_KEY);
  sessionOwner = null;
  localStorage.removeItem(USER_KEY);
  localStorage.removeItem('yb_tenant_id');
  sessionStorage.removeItem('milobid.reviewTab');

  // 退出登录必须断开 SSE，否则会用旧 token 继续收事件
  eventSource?.close();
  eventSource = null;
  eventStreamOpened = false;
  inFlightReads.clear();
}

/** 当前项目 ID。技术方案等业务接口需要它做作用域隔离。 */
export const PROJECT_KEY = 'yb_current_project';

export function projectStorageKey(): string {
  return `${PROJECT_KEY}:${workspaceKey()}`;
}

function workspaceKey(): string {
  if (!sessionOwner) return 'anonymous';
  try {
    const { tenantId, id } = JSON.parse(sessionOwner);
    return `${tenantId}:${id}`;
  } catch { return 'anonymous'; }
}

export function getProjectId(): string {
  return localStorage.getItem(projectStorageKey()) || '';
}

export function setProjectId(id: string) {
  localStorage.setItem(projectStorageKey(), id);
  inFlightReads.clear();
  window.dispatchEvent(new Event('milobid:project-changed'));
}

export function onWebProjectChange(listener: () => void): () => void {
  const onStorage = (event: StorageEvent) => {
    if (event.key === projectStorageKey() || event.key === null) listener();
  };
  window.addEventListener('milobid:project-changed', listener);
  window.addEventListener('storage', onStorage);
  return () => {
    window.removeEventListener('milobid:project-changed', listener);
    window.removeEventListener('storage', onStorage);
  };
}

/** 通知全局（侧边栏/顶栏/看板）项目元信息或列表有变更。 */
export function notifyProjectUpdated() {
  inFlightReads.clear();
  window.dispatchEvent(new Event('milobid:project-changed'));
}

/** 当前项目内活跃方案/文本 ID（按项目维度隔离存储）。 */
function docStorageKey(projectId?: string): string {
  const pid = projectId || getProjectId();
  return `yb_current_document:${workspaceKey()}:${pid}`;
}

export function getDocumentId(projectId?: string): string {
  return localStorage.getItem(docStorageKey(projectId)) || '';
}

export function setDocumentId(docId: string, projectId?: string) {
  const key = docStorageKey(projectId);
  if (docId) {
    localStorage.setItem(key, docId);
  } else {
    localStorage.removeItem(key);
  }
  inFlightReads.clear();
  window.dispatchEvent(new Event('milobid:document-changed'));
}

export function notifyDocumentUpdated() {
  inFlightReads.clear();
  window.dispatchEvent(new Event('milobid:document-changed'));
}

export function onWebDocumentChange(listener: () => void): () => void {
  const onStorage = (event: StorageEvent) => {
    if (!event.key || event.key.startsWith('yb_current_document')) listener();
  };
  window.addEventListener('milobid:document-changed', listener);
  window.addEventListener('milobid:project-changed', listener);
  window.addEventListener('storage', onStorage);
  return () => {
    window.removeEventListener('milobid:document-changed', listener);
    window.removeEventListener('milobid:project-changed', listener);
    window.removeEventListener('storage', onStorage);
  };
}

/**
 * 确保项目 ID 已就绪。
 *
 * 为什么需要：
 *   Web 版是多项目环境，所有业务接口都要 X-Project-Id。
 *   但前端是从桌面版移植的，没有「选择项目」的概念。
 *
 *   首次请求前读取最近使用的项目，空工作区等待用户创建工程。
 */
let projectReady: Promise<string> | null = null;

async function ensureProject(): Promise<string> {
  const existing = getProjectId();
  if (existing) {
    // 已缓存的项目 ID 直接用。
    //
    // 注意：不做存在性校验 —— 每个请求都校验会多一次往返，
    // 而且项目被删的情况极少。真失效时业务接口会报错，
    // 由调用方处理（见下面 ensureProjectValid 的场景）。
    return existing;
  }

  // 并发请求只发一次
  if (projectReady) return projectReady;

  const attempt = (async () => {
    const token = getAccessToken();
    // 没有 token 且非演示旁路时不发请求（登录前会 401，白白浪费）
    if (!token && !demoAuthBypass) return '';

    try {
      const headers: Record<string, string> = {
        'Content-Type': 'application/json',
      };
      if (token) headers.Authorization = `Bearer ${token}`;

      const res = await fetch(`${API_BASE}/projects/current`, {
        method: 'POST',
        headers,
        body: '{}',
      });
      if (!res.ok) {
        // 401 说明 token 还没就绪或已过期，不缓存失败结果
        if (res.status !== 401) {
          console.warn('[bridge] 获取项目失败', res.status);
        }
        return '';
      }
      const body = await res.json();
      const id = body?.data?.id || '';
      if (id && !getProjectId()) {
        setProjectId(id);
        console.log('[bridge] 当前项目:', id, body.data.name);
      }
      return getProjectId() || id;
    } catch (e) {
      console.warn('[bridge] 获取项目异常', e);
      return '';
    }
  })();

  projectReady = attempt;

  const id = await attempt;

  // 关键：没拿到就清掉缓存，下次请求会重试。
  // 否则一个失败的 Promise 会被永久复用，项目 ID 永远拿不到。
  if (!id) {
    projectReady = null;
  }

  return id;
}

/**
 * 校验当前项目是否仍然有效。
 *
 * 场景：用户在另一个标签页删了这个项目，或者本地缓存指向的项目
 * 已经被删除。这时业务接口会报 404 / 400，体验很差。
 *
 * 在应用启动时调一次，失效就重新取。
 */
export async function ensureProjectValid(): Promise<string> {
  const existing = getProjectId();
  const token = getAccessToken();
  if (!existing || (!token && !demoAuthBypass)) return ensureProject();

  try {
    const headers: Record<string, string> = {
      'Content-Type': 'application/json',
      'X-Project-Id': existing,
    };
    if (token) headers.Authorization = `Bearer ${token}`;

    const res = await fetch(`${API_BASE}/projects/select`, {
      method: 'POST',
      headers,
      body: JSON.stringify({ projectId: existing }),
    });
    if (res.ok) return existing;
  } catch {
    /* 网络问题，保持现状 */
    return existing;
  }

  // 项目不存在：清掉缓存重新取
  console.warn('[bridge] 缓存的项项目已失效，重新获取');
  clearProject();
  return ensureProject();
}

/** 清除项目（切换账号时调用）。 */
export function clearProject() {
  localStorage.removeItem(PROJECT_KEY);
  localStorage.removeItem(projectStorageKey());
  projectReady = null;
  inFlightReads.clear();
  window.dispatchEvent(new Event('milobid:project-changed'));
}

// ---------- HTTP 基础 ----------

/** 业务错误。结构与桌面版 IPC 抛出的错误对齐，前端的 catch 逻辑不用改。 */
export class BridgeError extends Error {
  code: string;
  detail?: unknown;

  constructor(code: string, message: string, detail?: unknown) {
    super(message);
    this.name = 'BridgeError';
    this.code = code;
    this.detail = detail;
  }
}

interface Envelope<T> {
  ok: boolean;
  data?: T;
  error?: { code: string; message: string; detail?: unknown };
}

/** 刷新令牌的并发控制：多个请求同时 401 时只发一次刷新。 */
let refreshPromise: Promise<boolean> | null = null;

async function tryRefresh(): Promise<boolean> {
  if (sessionOwner !== localStorage.getItem(USER_KEY)) return false;
  if (refreshPromise) return refreshPromise;
  const refresh = localStorage.getItem(REFRESH_KEY);
  if (!refresh) return false;

  const owner = sessionOwner;
  refreshPromise = (async () => {
    try {
      const res = await fetch(`${API_BASE}/auth/refresh`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ refreshToken: refresh }),
      });
      if (!res.ok) return false;

      const body = (await res.json()) as Envelope<{ accessToken: string; refreshToken: string }>;
      if (!body.ok || !body.data) return false;

      if (owner !== sessionOwner || owner !== localStorage.getItem(USER_KEY)) return false;
      if (refresh !== localStorage.getItem(REFRESH_KEY)) return !!getAccessToken();
      setTokens(body.data.accessToken, body.data.refreshToken);
      return true;
    } catch {
      return false;
    } finally {
      refreshPromise = null;
    }
  })();

  return refreshPromise;
}

/** 通知外层跳登录页。由 App 注册，避免 bridge 直接依赖路由。 */
let onUnauthorized: (() => void) | null = null;

export function setUnauthorizedHandler(fn: (() => void) | null) {
  onUnauthorized = fn;
}

export async function loadWebSession(signal: AbortSignal): Promise<WebSessionUser | null> {
  const fetchSession = () => {
    const token = getAccessToken();
    return fetch(`${API_BASE}/auth/me`, { signal, headers: token ? { Authorization: `Bearer ${token}` } : {} });
  };
  if (!getAccessToken() && !demoAuthBypass) return null;
  let response = await fetchSession();
  if (response.status === 401 && !demoAuthBypass && await tryRefresh()) response = await fetchSession();
  if (response.status === 401 && !demoAuthBypass) return null;
  return readResponse<WebSessionUser>(response);
}

interface WorkspaceRuntimeConfig {
  developer_mode?: ClientConfig['developer_mode'];
  concurrency_limit: ClientConfig['concurrency_limit'];
  image_model: Pick<ClientConfig['image_model'], 'concurrency_limit' | 'status'>;
  components: { file_parser: Pick<ClientConfig['components']['file_parser'], 'provider'> };
  technical_plan_default_export_template_id?: string;
  export_format?: ClientConfig['export_format'] | null;
}

export function loadWorkspaceRuntime(): Promise<WorkspaceRuntimeConfig> {
  return window.milobid.platform === 'web' ? request('/config/runtime', {}) : window.milobid.config.load();
}

export async function logoutWeb() {
  const refreshToken = localStorage.getItem(REFRESH_KEY);
  await request('/auth/logout', { refreshToken });
  clearTokens();
  clearProject();
  window.location.reload();
}

async function requestWithMethod<T>(
  method: 'GET' | 'POST' | 'PATCH' | 'DELETE',
  path: string,
  body?: unknown,
  opts?: {
    retry?: boolean;
    projectId?: string;
    signal?: AbortSignal;
  },
  read: (response: Response) => Promise<T> = readResponse<T>,
): Promise<T> {
  const headers: Record<string, string> = {};
  const hasJsonBody = method === 'POST' || method === 'PATCH' || body !== undefined;
  if (hasJsonBody) {
    headers['Content-Type'] = 'application/json';
  }

  const token = getAccessToken();
  if (token) headers.Authorization = `Bearer ${token}`;

  // 业务接口需要项目作用域。
  // 首次请求时可读取已有项目，空工作区没有项目作用域。
  const needsProject = !path.startsWith('/projects') &&
    !path.startsWith('/auth') &&
    !path.startsWith('/config') &&
    !path.startsWith('/upload') &&
    !path.startsWith('/health') &&
    !path.startsWith('/public');

  if (needsProject) {
    const pid = opts?.projectId ?? await ensureProject();
    if (pid) {
      headers['X-Project-Id'] = pid;
      // 文稿列表和切换操作只依赖项目，允许从已删除的缓存文稿恢复。
      const did = path.startsWith('/documents') ? '' : getDocumentId(pid);
      if (did) headers['X-Document-Id'] = did;
    }
  }

  let requestBody: string | undefined;
  if (hasJsonBody) {
    // 文件选择和拖放都可以传入尚在上传的伪路径，包含嵌套的附件字段。
    const pendingUploads = new Set<Promise<string>>();
    requestBody = JSON.stringify(body, (_key, value) => {
      if (typeof value === 'string') {
        const upload = uploadQueue.get(value);
        if (upload) pendingUploads.add(upload);
      }
      return value;
    });
    if (pendingUploads.size) await Promise.all(pendingUploads);
  }

  const res = await fetch(`${API_BASE}${path}`, {
    method,
    headers,
    ...(requestBody !== undefined ? { body: requestBody } : {}),
    signal: opts?.signal,
  });

  opts?.signal?.throwIfAborted();

  // 401：尝试刷新一次，失败则跳登录（演示旁路除外）
  if (res.status === 401 && opts?.retry !== false) {
    if (demoAuthBypass) {
      throw new BridgeError('UNAUTHORIZED', '演示旁路下请求仍返回 401，请检查服务端 DEMO_AUTH_BYPASS');
    }

    const refreshed = await tryRefresh();
    opts?.signal?.throwIfAborted();
    if (refreshed) return requestWithMethod<T>(method, path, body, { ...opts, retry: false }, read);

    clearTokens();
    onUnauthorized?.();
    throw new BridgeError('UNAUTHORIZED', '登录已过期，请重新登录');
  }

  return read(res);
}

async function request<T>(path: string, body?: unknown, opts?: {
  retry?: boolean;
  projectId?: string;
  signal?: AbortSignal;
}, read: (response: Response) => Promise<T> = readResponse<T>): Promise<T> {
  const title = operationTitle(path);
  const end = title ? beginOperation(title, opts?.projectId, path === '/export/word' ? (body as { requestId?: string })?.requestId : undefined) : undefined;
  try {
    return await requestWithMethod<T>('POST', path, body, opts, read);
  } finally {
    end?.();
  }
}

async function requestGet<T>(path: string, opts?: {
  retry?: boolean;
  projectId?: string;
  signal?: AbortSignal;
}, read: (response: Response) => Promise<T> = readResponse<T>): Promise<T> {
  return requestWithMethod<T>('GET', path, undefined, opts, read);
}

async function requestPatch<T>(path: string, body?: unknown, opts?: {
  retry?: boolean;
  projectId?: string;
  signal?: AbortSignal;
}, read: (response: Response) => Promise<T> = readResponse<T>): Promise<T> {
  return requestWithMethod<T>('PATCH', path, body, opts, read);
}

async function requestDelete<T>(path: string, opts?: {
  retry?: boolean;
  projectId?: string;
  signal?: AbortSignal;
}, read: (response: Response) => Promise<T> = readResponse<T>): Promise<T> {
  return requestWithMethod<T>('DELETE', path, undefined, opts, read);
}

export interface WordExportPdfPreviewData {
  blob: Blob;
  truncated: boolean;
  limit?: number;
  totalPages?: number;
}

export function loadWordExportPdfWithMeta(assetId: string, signal: AbortSignal): Promise<WordExportPdfPreviewData> {
  return request('/export/preview-word-pdf', { assetId }, { signal }, async response => {
    if (response.ok && response.headers.get('Content-Type')?.startsWith('application/pdf')) {
      const blob = await response.blob();
      const truncated = response.headers.get('X-Preview-Truncated') === 'true';
      const limitRaw = Number(response.headers.get('X-Preview-Limit') || '');
      const totalRaw = Number(response.headers.get('X-Preview-Total-Pages') || '');
      return {
        blob,
        truncated,
        limit: Number.isFinite(limitRaw) && limitRaw > 0 ? limitRaw : undefined,
        totalPages: Number.isFinite(totalRaw) && totalRaw > 0 ? totalRaw : undefined,
      };
    }
    await readResponse(response);
    throw new Error('服务器未返回分页预览');
  });
}

export function loadWordExportPdf(assetId: string, signal: AbortSignal): Promise<Blob> {
  return loadWordExportPdfWithMeta(assetId, signal).then((res) => res.blob);
}

export function getWebSourceStatus(signal: AbortSignal) {
  return request<{ available: boolean; fileName: string }>('/root/source-status', {}, { projectId: '', signal });
}

export async function downloadWebSource(fileName: string) {
  const blob = await downloadProtectedFile('/root/source', undefined, 'application/gzip');
  const url = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = url;
  link.download = fileName;
  link.click();
  window.setTimeout(() => URL.revokeObjectURL(url), 30000);
}

export function loadCredentialImage(assetId: string, signal: AbortSignal): Promise<Blob> {
  return downloadProtectedFile(`/assets/${encodeURIComponent(assetId)}/download?inline=1`, signal);
}

async function downloadProtectedFile(path: string, signal?: AbortSignal, contentType?: string): Promise<Blob> {
  const download = () => {
    const token = getAccessToken();
    return fetch(`${API_BASE}${path}`, {
      headers: token ? { Authorization: `Bearer ${token}` } : {},
      signal,
    });
  };
  let response = await download();
  if (response.status === 401 && !demoAuthBypass && await tryRefresh()) {
    response = await download();
  }
  if (!response.ok) await readResponse(response);
  if (contentType && !response.headers.get('Content-Type')?.includes(contentType)) {
    throw new Error('服务器未返回当前版本的源码归档');
  }
  return response.blob();
}

async function readResponse<T>(res: Response): Promise<T> {
  let envelope: Envelope<T>;
  try {
    envelope = (await res.json()) as Envelope<T>;
  } catch {
    throw new BridgeError('INVALID_RESPONSE', `服务响应格式错误（HTTP ${res.status}）`);
  }

  if (!envelope.ok) {
    const err = envelope.error || { code: 'UNKNOWN', message: '未知错误' };
    const message = String(err.message || '').trim() || err.code || '未知错误';
    throw new BridgeError(err.code || 'UNKNOWN', message, err.detail);
  }

  return envelope.data as T;
}

// ---------- 文件上传 ----------

/**
 * 上传队列：伪路径 → 上传 Promise。
 *
 * 桌面版 getPathForFile 是同步的（返回本地路径），
 * Web 版也必须同步返回（伪路径），同时后台上传。
 * 业务请求发送前由 bridge 等待所引用的文件上传完成。
 */
const uploadQueue = new Map<string, Promise<string>>();
/** 同一个 File 对象复用同一个伪路径（避免重复上传） */
const duplicateSelections = new Map<string, { id: string; file_name: string; file_path: string; extension: string; size: number; modified_at: string }>();
const uploadedFiles = new WeakMap<File, string>();

/** 预登记 + 上传，返回伪路径。
 *
 * 关键约束：**伪路径里的 ID 必须与后端一致**。
 *
 * 原实现用客户端随机 ID 造伪路径，但后端 Prepare 会自己生成一个
 * 不同的 ID 存进 entries —— 于是 import-tender-document 拿伪路径去
 * Resolve 时查不到，报 "上传文件不存在或已过期"。
 *
 * 解法：把客户端生成的 ID 透传给后端 Prepare，让两边用同一个 ID。
 * 这样 getPathForFile 可以同步返回正确的伪路径。
 */
function enqueueUpload(file: File): string {
  const localId =
    typeof crypto !== 'undefined' && 'randomUUID' in crypto
      ? crypto.randomUUID().replace(/-/g, '')
      : Math.random().toString(16).slice(2).padEnd(32, '0');

  const pseudo = `upload://${localId}`;

  const task = (async () => {
    try {
      // 1. 预登记（把 localId 传过去，保证两边 ID 一致）
      const prep = await request<{ id: string; pseudoPath: string }>('/upload/prepare', {
        fileName: file.name,
        size: file.size,
        uploadId: localId,
      });

      // 2. 上传内容（multipart，不能走 request 的 JSON 封装）
      const form = new FormData();
      form.append('file', file, file.name);

      const res = await fetch(`${API_BASE}/upload/raw`, {
        method: 'POST',
        headers: {
          ...(getAccessToken() ? { Authorization: `Bearer ${getAccessToken()}` } : {}),
          'X-Upload-Id': prep.id || localId,
        },
        body: form,
      });

      if (!res.ok) {
        // API 返回结构化错误，外层代理可能只返回 HTML 错误页。
        const error = res.headers.get('Content-Type')?.includes('application/json')
          ? (await res.json().catch(() => null) as Envelope<unknown> | null)?.error
          : undefined;
        if (error?.message && error.code !== 'INTERNAL') {
          throw new BridgeError(error.code || 'UPLOAD_FAILED', error.message, error.detail);
        }
        if (res.status === 413) throw new BridgeError('FILE_TOO_LARGE', '上传内容超过大小限制，请减小文件后重试');
        if (res.status === 408 || res.status === 504) throw new BridgeError('UPLOAD_TIMEOUT', '上传超时，请检查网络后重试');
        throw new BridgeError('UPLOAD_FAILED', `上传失败（HTTP ${res.status}），请稍后重试`);
      }
      await readResponse(res);
      return pseudo;
    } catch (e) {
      console.error('[bridge] 上传失败', file.name, e);
      throw e;
    }
  })();

  uploadQueue.set(pseudo, task);
  void task.then(() => {
    uploadQueue.delete(pseudo);
  }, () => {
    // 下一次选择同一个 File 对象时重新上传，原调用仍能收到这次的失败。
    uploadedFiles.delete(file);
  });
  return pseudo;
}

function rememberDuplicateSelection(file: File, path: string) {
  if (duplicateSelections.size >= 200) {
    const oldest = duplicateSelections.keys().next().value;
    if (oldest) duplicateSelections.delete(oldest);
  }
  duplicateSelections.set(path, {
    id: path, file_name: file.name, file_path: path,
    extension: file.name.match(/\.[^.]+$/)?.[0].toLowerCase() || '',
    size: file.size, modified_at: new Date(file.lastModified).toISOString(),
  });
}

// ---------- 命名转换 ----------

/** camelCase → kebab-case。loadState → load-state */
function kebab(s: string): string {
  return s.replace(/([a-z0-9])([A-Z])/g, '$1-$2').toLowerCase();
}

export interface AgentMonitorSession {
  taskId: string;
  kind: string;
  startedAt: string;
}

export interface WebAgentMonitorSnapshot {
  projectName: string;
  phase: 'idle' | 'running' | 'unhealthy';
  message: string;
  checkedAt: string;
  activeSessions: AgentMonitorSession[];
  recentTasks: AgentMonitorTask[];
  timeline?: AgentMonitorTimelineEvent[];
}

export function loadAgentMonitor(projectId: string, signal: AbortSignal) {
  return request<WebAgentMonitorSnapshot>('/agent/monitor', {}, { projectId, signal });
}

export interface AgentMonitorTimelineEvent {
  id: string;
  taskId: string;
  kind: string;
  type: string;
  at: string;
  stageId?: string;
  tool?: string;
  attempt?: number;
  status?: 'success' | 'error' | 'canceled';
}

export interface AgentMonitorTask extends AgentMonitorSession {
  status: string;
  error?: string;
  finishedAt?: string;
}

export interface AgentMonitorTaskDetail {
  task: AgentMonitorTask;
  active: boolean;
  timeline: AgentMonitorTimelineEvent[];
  outputs: Array<{ id: string; name: string; kind: string; version: number; sizeBytes: number; createdAt: string }>;
  hasMoreOutputs: boolean;
}

export function loadAgentMonitorTask(projectId: string, taskId: string, signal: AbortSignal) {
  return request<AgentMonitorTaskDetail>('/agent/monitor-task', { taskId }, { projectId, signal });
}

export async function downloadAgentMonitorOutput(projectId: string, taskId: string, assetId: string) {
  const path = `/agent/monitor-task/${encodeURIComponent(taskId)}/outputs/${encodeURIComponent(assetId)}/download`;
  const download = () => fetch(`${API_BASE}${path}`, {
    headers: {
      ...(getAccessToken() ? { Authorization: `Bearer ${getAccessToken()}` } : {}),
      'X-Project-Id': projectId,
    },
  });
  let response = await download();
  if (response.status === 401 && !demoAuthBypass && await tryRefresh()) response = await download();
  if (!response.ok) await readResponse(response);

  const disposition = response.headers.get('Content-Disposition') || '';
  const encodedFilename = disposition.match(/filename\*=UTF-8''([^;]+)/i)?.[1];
  const fallbackFilename = disposition.match(/filename="([^"]*)"/i)?.[1];
  let filename = fallbackFilename || 'agent-output';
  if (encodedFilename) {
    try {
      filename = decodeURIComponent(encodedFilename);
    } catch {
      filename = fallbackFilename || filename;
    }
  }

  const url = URL.createObjectURL(await response.blob());
  const link = document.createElement('a');
  link.href = url;
  link.download = filename;
  document.body.appendChild(link);
  link.click();
  link.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 30000);
}

export function subscribeAgentMonitor(
  projectId: string,
  onChange: () => void,
  onTimeline: (event: AgentMonitorTimelineEvent) => void,
) {
  const params = new URLSearchParams({ topics: 'agent.monitor', project_id: projectId });
  const token = getAccessToken();
  if (token) params.set('access_token', token);
  const source = new EventSource(`${API_BASE}/events?${params}`);
  source.addEventListener('ready', onChange);
  source.addEventListener('agent.monitor', (event) => {
    let payload: AgentMonitorTimelineEvent;
    try {
      payload = JSON.parse(event.data);
    } catch {
      return;
    }
    if (payload?.id && payload.taskId && payload.type && payload.at) {
      onTimeline(payload);
    } else {
      onChange();
    }
  });
  return () => source.close();
}

// ---------- SSE ----------

type Listener = (data: any) => void;

const listeners = new Map<string, Set<Listener>>();
let eventSource: EventSource | null = null;
let connectedTopics = new Set<string>();
let eventStreamOpened = false;
let eventSourceConnectScheduled = false;
const eventReconnectListeners = new Set<() => void>();

/** 对同一时间窗内并发发出的只读列表请求做 in-flight 合并，避免顶栏/侧栏/看板重复拉取。 */
const inFlightReads = new Map<string, Promise<unknown>>();
function coalesceRead<T>(key: string, loader: () => Promise<T>): Promise<T> {
  const existing = inFlightReads.get(key) as Promise<T> | undefined;
  if (existing) return existing;
  const promise = loader().finally(() => {
    if (inFlightReads.get(key) === promise) {
      inFlightReads.delete(key);
    }
  });
  inFlightReads.set(key, promise);
  return promise;
}

export function onWebEventReconnect(listener: () => void): () => void {
  eventReconnectListeners.add(listener);
  return () => { eventReconnectListeners.delete(listener); };
}

export function loadWebTechnicalPlan<T>(projectId: string, signal: AbortSignal): Promise<T> {
  return request<T>('/technical-plan/load-state', {}, { projectId, signal });
}

export interface WebProjectTaskStatus {
  message?: string;
  startedAt?: string;
  fix?: 'batch' | 'single';
  taskId: string;
  type: string;
  status: string;
  progress?: number;
  phase?: string;
  phaseProgress?: number;
}

export function loadWebProjectHistory(projectId: string, signal: AbortSignal) {
  return request<WebProjectTaskStatus[]>('/tasks/project-status?history=1', {}, { projectId, signal });
}

export function loadWebProjectTasks(projectId: string, signal: AbortSignal) {
  return request<WebProjectTaskStatus[]>('/tasks/project-status', {}, { projectId, signal });
}

export interface WebPetSettings {
  installed: boolean;
  enabled: boolean;
  placement: 'left' | 'right';
}

export type WebPetChange = { action: 'install' | 'uninstall' | 'enable' | 'disable' }
  | { action: 'configure'; placement: WebPetSettings['placement'] };

export function loadWebPetSettings(signal: AbortSignal) {
  return request<WebPetSettings>('/config/web-pet', {}, { signal });
}

export function updateWebPetSettings(change: WebPetChange) {
  return request<WebPetSettings>('/config/web-pet/update', change);
}

export function subscribeWebPetSettings(listener: () => void) {
  return subscribe('web-pet', listener);
}

function topicKey(topic: string) {
  return topic;
}

function ensureEventSource() {
  const topics = [...connectedTopics];
  if (topics.length === 0) return;

  const token = getAccessToken();
  // 没有 token 就不建连。setTokens 会在登录后重新调用这里。
  if (!token) return;

  // EventSource 不能设请求头，令牌走 query（后端 bearerToken 已兼容）
  const url = `${API_BASE}/events?topics=${encodeURIComponent(topics.join(','))}&access_token=${encodeURIComponent(token)}`;

  eventSource?.close();
  eventSource = new EventSource(url);

  eventSource.onopen = () => {
    // 连上后才算真正订阅成功
    console.log('[bridge] SSE 已连接，topics:', topics.join(','));
    if (eventStreamOpened) eventReconnectListeners.forEach(listener => listener());
    eventStreamOpened = true;
  };

  eventSource.onmessage = () => {
    /* 默认事件不用 */
  };

  // 每个 topic 一个 event listener
  topics.forEach((topic) => {
    eventSource!.addEventListener(topic, (ev) => {
      const set = listeners.get(topicKey(topic));
      if (!set) return;
      let data: any;
      try {
        data = JSON.parse((ev as MessageEvent).data);
      } catch {
        data = (ev as MessageEvent).data;
      }
      set.forEach((fn) => {
        try {
          fn(data);
        } catch (e) {
          console.error('[bridge] 事件回调异常', topic, e);
        }
      });
    });
  });

  eventSource.onerror = () => {
    // EventSource 会自动重连。这里只记日志，不手动处理。
    console.warn('[bridge] SSE 连接中断，浏览器将自动重连');
  };
}

function scheduleEventSource() {
  if (eventSourceConnectScheduled) return;
  eventSourceConnectScheduled = true;
  queueMicrotask(() => {
    eventSourceConnectScheduled = false;
    ensureEventSource();
  });
}

function subscribe(topic: string, cb: Listener): () => void {
  if (!listeners.has(topic)) {
    listeners.set(topic, new Set());
    if (!connectedTopics.has(topic)) {
      connectedTopics.add(topic);
      // 合并同一渲染周期内的多个 topic 订阅，只建立一次 SSE 连接
      scheduleEventSource();
    }
  }
  listeners.get(topic)!.add(cb);

  // 惰性建连
  if (!eventSource) scheduleEventSource();

  return () => {
    const set = listeners.get(topic);
    if (!set) return;
    set.delete(cb);
    // 不主动关闭连接：重连成本高，且 topic 可能很快又被订阅
  };
}

/**
 * 事件订阅映射：bridge 的 onXxx → SSE topic。
 *
 * 桌面版有 30 个 onXxx，Web 版合并成 12 个 topic。
 * 见 docs/web-migration/01-bridge-contract.md §4。
 *
 * 未列出的 onXxx 返回空取消函数（避免前端崩溃）。
 */
const EVENT_TOPIC: Record<string, string> = {
  'tasks.onTaskEvent': 'task',
  'agent.onStatus': 'agent.status',
  'agent.onQuestion': 'agent.question',
  'autoConfirmation.onChanged': 'auto-confirmation',
  'knowledgeBase.onEvent': 'knowledge-base',
  'export.onWordExportProgress': 'export.progress',
  'database.onStatus': 'database.status',
  'developerTokenStats.onChanged': 'usage.changed',
  'notice.onChanged': 'notice',
};


/**
 * 弹浏览器文件选择框并等用户选完。
 *
 * 为什么需要：桌面版的「点按钮上传」会调主进程弹系统文件框，
 * Web 端没有这个能力。浏览器只能通过 <input type="file"> 选文件，
 * 而且必须在用户点击的手势上下文里触发。
 *
 * 注意：用户取消时 input 的 change 事件不触发，
 * 所以用 window 的 focus 事件兜底（选完或取消都会回到窗口）。
 */
// Offer files accepted by either MinerU mode without delaying the browser picker.
const documentSourceExtensions = '.doc,.docx,.pdf,.wps,.txt,.md,.markdown,.xls,.xlsx,.ppt,.pptx,.png,.jpg,.jpeg,.jp2,.webp,.gif,.bmp,.html';

function pickFilesFromBrowser(accept: string): Promise<File[]> {
  return new Promise((resolve) => {
    const input = document.createElement('input');
    input.type = 'file';
    input.accept = accept;
    input.multiple = true;
    input.style.cssText = 'position:fixed;left:-9999px;width:1px;height:1px;opacity:0';

    let settled = false;
    const finish = (files: File[]) => {
      if (settled) return;
      settled = true;
      input.remove();
      window.removeEventListener('focus', onFocus);
      resolve(files);
    };

    const onFocus = () => {
      // 回到窗口后给 change 一点时间；没 change 说明用户取消了
      setTimeout(() => finish([]), 600);
    };

    input.addEventListener('change', () => {
      finish(Array.from(input.files || []));
    });

    document.body.appendChild(input);
    input.click();
    // 取消场景：焦点回窗口时收尾
    setTimeout(() => window.addEventListener('focus', onFocus, { once: true }), 0);
  });
}

// ---------- Web 端不适用 / 降级接口 ----------
//
// 这些接口在桌面版承担本地能力（授权、插件、字体、系统信息），
// Web 端没有对应实现。统一返回合理的默认值，
// 避免调用时抛 404 让页面报错或弹错。

const WEB_NOOP_HANDLERS: Record<string, (...args: any[]) => unknown> = {
  /** 授权相关：Web 版由服务端统一鉴权，不做本地授权校验 */
  'license.getStatus': () => Promise.resolve({ status: 'activated', type: 'web', expireAt: null, daysLeft: null }),
  'license.refresh': () => Promise.resolve({ status: 'activated', type: 'web', expireAt: null, daysLeft: null }),
  'license.importOfflineFile': () => Promise.reject(new Error('Web 版不支持离线授权')),
  'license.activateOfflineCode': () => Promise.reject(new Error('Web 版不支持离线授权')),

  /** 服务可用性：Web 版所有能力都在线 */
  'available.getStatus': () => Promise.resolve({ available: true, reason: '' }),
  'requiredOnlineServices.getStatus': () => Promise.resolve({ ok: true, services: [] }),

  /** 界面跳转：Web 版由路由管理 */
  'ui.setCurrentView': () => Promise.resolve(),

  /** 配置读取（前端只读免授权天数、过期弹窗开关） */
  'config.freeLicenseDays': () => Promise.resolve(0),
  'config.expirePopupEnabled': () => Promise.resolve(false),
  'config.expirePopupDismissible': () => Promise.resolve(true),
  'config.openConfigFolder': () => Promise.reject(new Error('Web 工作台通过设置页管理服务器配置')),

  /** 智能体自检报告：桌面版写文件；Web 版触发浏览器下载 */
  'agent.exportSelfCheckReport': (payload: unknown) => {
    const report = payload && typeof payload === 'object' ? payload as Record<string, unknown> : {};
    const text = typeof report.detail_text === 'string' && report.detail_text
      ? report.detail_text
      : JSON.stringify(report, null, 2);
    const blob = new Blob([text], { type: 'text/plain;charset=utf-8' });
    const link = document.createElement('a');
    link.href = URL.createObjectURL(blob);
    link.download = `pi-agent-self-check-${new Date().toISOString().slice(0, 19).replace(/[:T]/g, '-')}.txt`;
    link.click();
    URL.revokeObjectURL(link.href);
    return Promise.resolve({ success: true, message: '智能体自检报告已下载', path: link.download });
  },

  'ai.chat': (payload: ChatCompletionRequest) => requestAI('/ai/chat', payload),
  'ai.requestJson': (payload: JsonCompletionRequest) => requestAI('/ai/request-json', payload),

  /** 开发者独立窗口：Web 版不提供 */
  'developerTokenStats.openWindow': () => {
    const url = new URL(window.location.href);
    url.searchParams.set('window', 'token-stats');
    window.open(url.toString(), '_blank', 'noopener,noreferrer');
    return { success: true };
  },
  'developerAgentMonitor.openWindow': () => {
    const url = new URL(window.location.href);
    url.searchParams.set('window', 'agent-monitor');
    window.location.assign(url);
    return Promise.resolve({ success: true });
  },

  /** 插件：Web 版不支持本地插件 */
  'plugins.getAvailablePlugins': () => Promise.resolve([]),
  'plugins.install': () => Promise.reject(new Error('Web 版不支持安装本地插件')),
  'plugins.installOffline': () => Promise.reject(new Error('Web 版不支持安装本地插件')),
  'plugins.uninstall': () => Promise.reject(new Error('Web 版不支持卸载本地插件')),
  'plugins.enable': () => Promise.reject(new Error('Web 版不支持启用本地插件')),
  'plugins.disable': () => Promise.reject(new Error('Web 版不支持禁用本地插件')),
  'plugins.update': () => Promise.reject(new Error('Web 版不支持更新本地插件')),
  'plugins.checkUpdates': () => Promise.resolve([]),
  'plugins.updateAll': () => Promise.resolve({ updated: 0 }),
  'plugins.openConfig': () => Promise.resolve(),
  'plugins.refreshMarket': () => Promise.resolve([]),
  'plugins.clearUpdateFailedState': () => Promise.resolve(),
  'plugins.notifyEvent': () => Promise.resolve(),

  /** 依赖检测：Web 版无需本地依赖 */
  'dependencies.check': () => Promise.resolve({ ok: true, missing: [] }),
  'dependencies.list': () => Promise.resolve([]),
  'dependencies.install': () => Promise.resolve({ success: true }),

  'developerLayoutFigure.reset': () => request('/developer-layout-figure/reset', {}),
  'developerLayoutFigure.render': (payload: DeveloperLayoutFigureRequest) =>
    request('/developer-layout-figure/render', payload),
  'developerLayoutFigure.renderPreview': (html: string, config: unknown) =>
    requestTemplatePreview(html, config, '/developer-layout-figure/render-preview'),
  'developerExpansionReplaceTest.run': async (payload: DeveloperExpansionReplaceTestPayload) => {
    const { createDeveloperExpansionReplaceTestService } = await import('../../../shared/developerExpansionReplaceTest.mjs');
    return createDeveloperExpansionReplaceTestService({
      aiService: {
        async collectJsonResponse({ messages, normalizer, validator, repairMessagesBuilder, failureMessage }) {
          const readPatch = async (input: typeof messages) => {
            const value = await request<unknown>('/ai/developer-expansion-json', { messages: input });
            const patch = normalizer(value);
            try {
              validator(patch);
            } catch (failure) {
              return { value, error: failure instanceof Error ? failure.message : String(failure) };
            }
            return { patch };
          };
          const first = await readPatch(messages);
          if (first.patch) return first.patch;
          const fixed = await readPatch(repairMessagesBuilder({
            invalidContent: JSON.stringify(first.value),
            issues: [first.error],
          }));
          if (fixed.patch) return fixed.patch;
          throw new Error(`${failureMessage || '扩写替换结果无效'}：${fixed.error}`);
        },
      },
    }).run(payload);
  },

  /**
   * 可行性研究报告（Web 版）。
   *
   * 状态、资料解析、目录、正文全部落库，
   * 只有 AI 生成（分析/目录/正文）走 agent 服务。
   */
  'tasks.startFeasibilityContent': (payload?: unknown) => request('/tasks/start-feasibility-content', payload || {}),
  'tasks.pauseFeasibilityContent': () => request('/tasks/pause-feasibility-content', {}),
  'feasibilityReport.loadState': () => request('/feasibility-report/load-state', {}),
  'feasibilityReport.importSourceDocuments': async (filePaths?: string[]) => {
    let paths = filePaths;
    if (!paths || paths.length === 0) {
      const files = await pickFilesFromBrowser(documentSourceExtensions);
      if (files.length === 0) return { success: false, message: '未选择文件', sourceFiles: [] };
      paths = files.map((f) => window.milobid.file.getPathForFile(f) as string).filter(Boolean);
    }
    return request('/feasibility-report/import-source-documents', { filePaths: paths });
  },
  'feasibilityReport.removeSourceDocument': (sourceId: string) =>
    request('/feasibility-report/remove-source-document', { sourceId }),
  'feasibilityReport.readSourceMarkdown': (sourceId: string) =>
    request('/feasibility-report/read-source-markdown', { sourceId }),
  'feasibilityReport.readCombinedSourceMarkdown': () =>
    request('/feasibility-report/read-combined-source-markdown', {}),
  'feasibilityReport.updateStep': (step: string) =>
    request('/feasibility-report/update-step', { step }),
  'feasibilityReport.saveProjectInfo': (projectInfo: unknown) =>
    request('/feasibility-report/save-project-info', projectInfo as Record<string, unknown>),
  'feasibilityReport.saveAnalysis': (markdown: string) =>
    request('/feasibility-report/save-analysis', { markdown }),
  'feasibilityReport.saveOutlineConfig': (payload: unknown) =>
    request('/feasibility-report/save-outline-config', payload as Record<string, unknown>),
  'feasibilityReport.saveOutline': (payload: unknown) =>
    request('/feasibility-report/save-outline', payload as Record<string, unknown>),
  'feasibilityReport.saveKeyParameters': (markdown: string) =>
    request('/feasibility-report/save-key-parameters', { markdown }),
  'feasibilityReport.saveChapterContent': (payload: unknown) =>
    request('/feasibility-report/save-chapter-content', payload as Record<string, unknown>),
  'feasibilityReport.clear': () => request('/feasibility-report/clear', {}),

  /**
   * 资信库（Web 版）。
   *
   * 数据存服务端：企业档案 + 证书/人员/业绩/材料/图片。
   * 保存类接口返回完整快照，前端直接 setSnapshot。
   */
  'credentialLibrary.load': () => request('/credential-library/load', {}),
  'credentialLibrary.saveProfile': (partial: unknown) =>
    request('/credential-library/save-profile', partial as Record<string, unknown>),
  'credentialLibrary.addProfileImages': (fieldKey: unknown, filePaths: unknown) =>
    request('/credential-library/add-profile-images', { fieldKey, filePaths }),
  'credentialLibrary.deleteImage': (imageId: unknown) =>
    request('/credential-library/delete-image', { imageId }),
  'credentialLibrary.saveCertificate': (payload: unknown) =>
    request('/credential-library/save-certificate', payload as Record<string, unknown>),
  'credentialLibrary.deleteCertificate': (id: unknown) =>
    request('/credential-library/delete-certificate', { id }),
  'credentialLibrary.saveEmployee': (payload: unknown) =>
    request('/credential-library/save-employee', payload as Record<string, unknown>),
  'credentialLibrary.deleteEmployee': (id: unknown) =>
    request('/credential-library/delete-employee', { id }),
  'credentialLibrary.saveProject': (payload: unknown) =>
    request('/credential-library/save-project', payload as Record<string, unknown>),
  'credentialLibrary.deleteProject': (id: unknown) =>
    request('/credential-library/delete-project', { id }),
  'credentialLibrary.saveOtherMaterial': (payload: unknown) =>
    request('/credential-library/save-other-material', payload as Record<string, unknown>),
  'credentialLibrary.deleteOtherMaterial': (id: unknown) =>
    request('/credential-library/delete-other-material', { id }),
  'credentialLibrary.importTestData': (uploadedFolder: { manifest: string; files: Record<string, string> }) =>
    request('/credential-library/import-test-data', uploadedFolder),

  /** 存储路径：Web 端由服务端管理 */
  'storage.getPaths': () => Promise.resolve({ dataDir: '', tempDir: '' }),
  'storage.openDataDir': () => Promise.resolve(),
};

// ---------- ROOT 层 ----------

const ROOT_METHOD_PATH: Record<string, string> = {
  getVersion: '/root/get-version',
};

const ROOT_LOCAL: Record<string, (...args: any[]) => unknown> = {
  // Web 版无此概念，返回「已启用」让提示不出现
  getGpuHardwareAccelerationStatus: () => ({ enabled: true, configured: true, restartRequired: false }),
  saveGpuHardwareAccelerationPreference: () => ({ success: true, enabled: true, configured: true, restartRequired: false }),
  startGpuHardwareAccelerationTrial: () => ({ success: true }),
  relaunchWithGpuHardwareAccelerationDisabled: () => ({ success: true }),
  // 更新相关：Web 版整块砍掉
  checkUpdate: () => ({ hasUpdate: false, latestVersion: '', currentVersion: __APP_VERSION__ }),
  getUpdateDownloadUrl: () => '',
  quitAndInstall: () => ({ success: false, message: 'Web 版无需安装' }),
  openExternal: (url: string) => {
    // 只允许 http/https，防 javascript: 伪协议
    if (/^https?:\/\//i.test(url)) window.open(url, '_blank', 'noopener,noreferrer');
    return { success: true };
  },
};

// ---------- 命名空间 ----------

/**
 * Web 版不提供的命名空间。
 *
 * database：桌面版用它等待本地 SQLite 迁移完成，Web 版数据库在服务端、
 *           进程启动时已迁移完毕，不存在这个概念。不暴露可让
 *           WorkspaceDatabaseGate 走「无 database 即放行」分支。
 */
const OMITTED_NAMESPACES = new Set(['database', 'workspace-database']);

async function requestTemplatePreview(html: string, config: unknown, path = '/templates/render-preview') {
  const result = await request<{ key: string; bytes: string; roles: string[] | null }>(
    path, { html, config },
  );
  return {
    key: result.key,
    bytes: Uint8Array.from(atob(result.bytes), (character) => character.charCodeAt(0)),
    roles: result.roles ?? [],
  };
}

async function requestWordPreview(path: string, input: { sectionId: string } | { nodeId: string }): Promise<Uint8Array | null> {
  const base64 = await request<string | null>(path, input);
  return base64 ? Uint8Array.from(atob(base64), (character) => character.charCodeAt(0)) : null;
}

/**
 * 命名空间级的本地实现。
 *
 * 为什么需要：
 *   有些方法不适合走通用「POST /api/ns/method-kebab」——
 *   例如 assets.download 要返回一个可直接放进 <a href> 的 URL，
 *   而不是发一次 POST 拿 JSON。
 *
 * 键格式：`命名空间.方法名`
 */
async function downloadCheckWorkbook(path: string, filename: string, payload: unknown) {
    const token = getAccessToken();
    const projectId = await ensureProject();
    const res = await fetch(`${API_BASE}${path}`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        ...(token ? { Authorization: `Bearer ${token}` } : {}),
        ...(projectId ? { 'X-Project-Id': projectId } : {}),
      },
      body: JSON.stringify(payload || {}),
    });
    if (!res.ok || !res.headers.get('Content-Type')?.includes('spreadsheetml')) {
      await readResponse(res);
      throw new Error('服务器没有返回 Excel 工作簿');
    }
    const url = URL.createObjectURL(await res.blob());
    const link = document.createElement('a');
    link.href = url;
    link.download = filename;
    document.body.appendChild(link);
    link.click();
    link.remove();
    setTimeout(() => URL.revokeObjectURL(url), 30000);
    return { success: true, path: filename, message: 'Excel 已下载' };
}

const NS_LOCAL: Record<string, (...args: any[]) => unknown> = {
  'ai.testImageModel': () => request('/ai/test-image-model', {}),
  'projects.current': (options?: { projectId?: string }) => {
    const pid = options?.projectId || getProjectId();
    return coalesceRead(`projects.current:${workspaceKey()}:${pid}`, () =>
      request('/projects/current', { projectId: pid }),
    );
  },
  'projects.list': () =>
    coalesceRead(`projects.list:${workspaceKey()}`, () => request('/projects/list', {})),

  // Web 端不适用的接口先铺底，后面同名实现会覆盖
  ...WEB_NOOP_HANDLERS,

  'systemFonts.list': () => request<string[]>('/config/list-system-fonts', {}),

  /**
   * 导出废标检查报告（Web 版适配）。
   */
  'rejectionCheck.exportExcel': (payload: unknown) =>
    downloadCheckWorkbook('/rejection-check/export-excel', '废标检查结果.xlsx', payload),

  'rejectionCheck.importDocument': async (role: string, filePaths?: string[]) => {
    const paths = filePaths?.length
      ? filePaths
      : (await pickFilesFromBrowser('.docx,.doc,.wps,.pdf,.md,.markdown,.txt,.xls,.xlsx')).map(enqueueUpload);
    if (!paths.length) return { success: false, message: '已取消选择' };
    return request('/rejection-check/import-document', { role, filePaths: paths });
  },

  /**
   * 选择文件（Web 版适配）。
   *
   * 桌面版弹系统文件选择框；Web 端返回空数组，
   * 由页面自己的 <input type="file"> 负责选文件。
   */
  'file.selectDuplicateCheckFiles': async (options?: { multiple?: boolean; filePaths?: string[] }) => {
    const paths = options?.filePaths?.length
      ? options.filePaths
      : (await pickFilesFromBrowser('.docx,.doc,.wps,.pdf,.md,.markdown,.txt,.xls,.xlsx')).map((file) => {
        const path = enqueueUpload(file);
        rememberDuplicateSelection(file, path);
        return path;
      });
    const files = (options?.multiple === false ? paths.slice(0, 1) : paths)
      .map((path) => duplicateSelections.get(path))
      .filter((file) => file && /^\.(docx?|wps|pdf|md|markdown|txt|xlsx?)$/i.test(file.extension));
    return { success: files.length > 0, message: files.length ? '' : paths.length ? '未选择支持的文件类型' : '已取消选择', files };
  },
  'file.selectBlindCheckTenderFile': async () => {
    const [file] = await pickFilesFromBrowser('.pdf,.doc,.docx,.wps');
    if (!file) return { success: false, message: '已取消选择', files: [] };
    if (!/\.(pdf|doc|docx|wps)$/i.test(file.name)) return { success: false, message: '请选择 PDF 或 Word 招标文件', files: [] };
    const path = window.milobid.file.getPathForFile(file);
    const info = duplicateSelections.get(path);
    return { success: Boolean(info), message: info ? '' : '无法读取文件', files: info ? [info] : [] };
  },
  'file.selectBlindCheckFile': async (options?: {filePaths?: string[]}) => {
    const selected = options?.filePaths?.[0];
    if (selected) {
      const file = duplicateSelections.get(selected);
      const files = file?.extension === '.docx' ? [file] : [];
      return { success: files.length > 0, message: files.length ? '' : '请选择 .docx 文件', files };
    }
    const [file] = await pickFilesFromBrowser('.docx');
    if (!file) return { success: false, message: '已取消选择', files: [] };
    if (!/\.docx$/i.test(file.name)) return { success: false, message: '请选择 .docx 文件', files: [] };
    const path = window.milobid.file.getPathForFile(file);
    const info = duplicateSelections.get(path);
    return { success: Boolean(info), message: info ? '' : '无法读取文件', files: info ? [info] : [] };
  },

  /**
   * 导出模板 CRUD（Web 版适配）。
   *
   * 系统预设由前端 DEFAULT_EXPORT_FORMAT 提供，后端只存用户自建模板。
   */
  'knowledgeBase.uploadDocuments': async (folderId: string, filePaths?: string[]) => {
    const paths = filePaths?.length
      ? filePaths
      : (await pickFilesFromBrowser('.doc,.docx,.pdf,.wps,.txt,.md,.markdown,.xls,.xlsx')).map(enqueueUpload);
    if (!paths.length) return { success: false, message: '未选择文档', documents: [] };
    return request('/knowledge-base/upload-documents', { folderId, filePaths: paths });
  },

  /**
   * 导入招标文件（Web 版）。
   *
   * 桌面版：不传 filePaths 时后端弹系统文件选择框。
   * Web 端：浏览器做不到（需用户手势），改为**弹隐藏的 <input type="file">**，
   * 用户选完文件 → 上传得到伪路径 → 再调接口。
   *
   * 这是「点击上传」这条路径能走通的关键 ——
   * 拖拽上传走 onDropFiles，本来就有 File 对象；
   * 只有点按钮才有这个问题。
   */
  'technicalPlan.importTenderDocument': async (filePaths?: string[]) => {
    let paths = filePaths;
    if (!paths || paths.length === 0) {
      const files = await pickFilesFromBrowser(documentSourceExtensions);
      if (files.length === 0) {
        return { success: false, message: '未选择文件' };
      }
      paths = files.map((f) => window.milobid.file.getPathForFile(f) as string).filter(Boolean);
    }
    return request('/technical-plan/import-tender-document', { filePaths: paths });
  },

  /**
   * 导入原方案文件（Web 版）：同 importTenderDocument，
   * 无参时弹浏览器文件选择框。
   */
  'technicalPlan.importOriginalPlanDocument': async (filePaths?: string[]) => {
    let paths = filePaths;
    if (!paths || paths.length === 0) {
      const files = await pickFilesFromBrowser('.doc,.docx,.pdf,.wps,.txt,.md,.markdown,.xls,.xlsx');
      if (files.length === 0) return { success: false, message: '未选择文件' };
      paths = files.map((f) => window.milobid.file.getPathForFile(f) as string).filter(Boolean);
    }
    return request('/technical-plan/import-original-plan-document', { filePaths: paths });
  },

  'technicalPlan.saveBidAnalysisConfig': (payload: unknown) =>
    request<TechnicalPlanState>('/technical-plan/save-bid-analysis-config', payload),
  'technicalPlan.previewContentWord': (sectionId: string) =>
    requestWordPreview('/technical-plan/preview-content-word', { sectionId }),
  'technicalPlan.previewBusinessChapterWord': (nodeId: string) =>
    requestWordPreview('/technical-plan/preview-business-chapter-word', { nodeId }),
  'technicalPlan.updateTenderDocRole': (sourceId: string, docRole: string) =>
    request('/technical-plan/update-tender-doc-role', { sourceId, docRole }),
  'documents.list': (query?: { docType?: string; status?: string }) => {
    const params = new URLSearchParams();
    if (query?.docType) params.set('docType', query.docType);
    if (query?.status) params.set('status', query.status);
    const qs = params.toString();
    const pid = getProjectId();
    return coalesceRead(`documents.list:${workspaceKey()}:${pid}:${qs}`, () =>
      requestGet(`/documents${qs ? `?${qs}` : ''}`),
    );
  },
  'documents.create': async (payload: unknown) => {
    const res = await request<{ document?: { id?: string } }>('/documents', payload || {});
    if (res?.document?.id) setDocumentId(res.document.id);
    return res;
  },
  'documents.update': async (id: string, payload: unknown) => {
    const res = await requestPatch(`/documents/${encodeURIComponent(id)}`, payload || {});
    notifyDocumentUpdated();
    return res;
  },
  'documents.activate': async (id: string) => {
    const res = await request<{ document?: { id?: string } }>(`/documents/${encodeURIComponent(id)}/activate`, {});
    if (res?.document?.id) setDocumentId(res.document.id);
    return res;
  },
  'documents.setPrimary': async (id: string) => {
    const res = await request(`/documents/${encodeURIComponent(id)}/set-primary`, {});
    notifyDocumentUpdated();
    return res;
  },
  'documents.delete': async (id: string) => {
    const res = await requestDelete(`/documents/${encodeURIComponent(id)}`);
    if (getDocumentId() === id) setDocumentId('');
    else notifyDocumentUpdated();
    return res;
  },
  'variants.list': () => requestGet('/variants/list'),
  'variants.snapshot': (payload?: { name?: string; strategyNote?: string }) =>
    request('/variants/snapshot', payload || {}),
  'variants.batchGenerate': (payload: unknown) => request('/variants/batch-generate', payload),
  'variants.activate': (id: string) => request(`/variants/${encodeURIComponent(id)}/activate`, {}),
  'variants.delete': (id: string) => requestDelete(`/variants/${encodeURIComponent(id)}`),
  'evaluation.start': (payload?: { variantIds?: string[]; includeCurrent?: boolean }) =>
    request('/evaluation/start', payload || {}),
  'evaluation.list': () => requestGet('/evaluation/list'),
  'evaluation.get': (id: string) => requestGet(`/evaluation/${encodeURIComponent(id)}`),
  'evaluation.applyFix': (
    id: string,
    payload: { itemId: string; sectionId: string; customNote?: string },
  ) => request(`/evaluation/${encodeURIComponent(id)}/apply-fix`, payload),
  'charts.list': () => requestGet('/charts/list'),
  'charts.aiInitSchedule': (payload?: { totalDurationDays?: number; startDate?: string; customPrompt?: string }) =>
    request('/charts/ai-init-schedule', payload || {}),
  'charts.save': (payload: unknown) => request('/charts/save', payload || {}),
  'charts.render': (id: string, payload?: { pngBase64?: string; imageDataUrl?: string; grayscale?: boolean }) =>
    request(`/charts/${encodeURIComponent(id)}/render`, payload || {}),
  'charts.delete': (id: string) => requestDelete(`/charts/${encodeURIComponent(id)}`),
  'charts.uploadBasemap': async (file: File) => {
    const sendUpload = async () => {
      const token = getAccessToken();
      const pid = await ensureProject();
      const form = new FormData();
      form.append('file', file);
      const headers: Record<string, string> = {};
      if (token) headers.Authorization = `Bearer ${token}`;
      if (pid) headers['X-Project-Id'] = pid;
      return fetch(`${API_BASE}/charts/upload-basemap`, {
        method: 'POST',
        headers,
        body: form,
      });
    };
    let res = await sendUpload();
    if (res.status === 401 && !demoAuthBypass && await tryRefresh()) {
      res = await sendUpload();
    }
    return readResponse(res);
  },
  'technicalPlan.openBidTemplate': async () => {
    const result = await request<{ success: boolean; assetId?: string; message?: string }>('/technical-plan/open-bid-template', {});
    if (result.success && result.assetId) {
      const link = document.createElement('a');
      link.href = NS_LOCAL['assets.download'](result.assetId) as string;
      link.download = '投标模版.docx';
      link.click();
    }
    return result;
  },

  'templates.list': () => request('/templates/list', {}),
  'templates.get': (templateId: string) => request('/templates/get', { templateId }),
  'templates.create': (config: unknown) => request('/templates/create', { config }),
  'templates.update': (templateId: string, config: unknown) =>
    request('/templates/update', { templateId, config }),
  'templates.delete': (templateId: string) => request('/templates/delete', { templateId }),
  'templates.duplicate': (templateId: string) => request('/templates/duplicate', { templateId }),

  'templates.renderPreview': requestTemplatePreview,

  /**
   * 盲检预设列表（Web 版适配）。
   */
  'blindCheck.importProjectBid': (assetId: string) => request('/blind-check/import-file', { assetId }),
  'rejectionCheck.importProjectBids': (assetIds: string[], replaceBids = false) =>
    request('/rejection-check/import-document', { role: 'bid', assetIds, replaceBids }),
  'blindCheck.listPresets': () => request('/blind-check/list-presets', {}),

  /**
   * 我的预设管理。
   */
  'blindCheck.createPreset': (payload: unknown) => request('/blind-check/create-preset', payload),
  'blindCheck.updatePreset': (presetId: string, patch: unknown) => request('/blind-check/update-preset', { presetId, patch }),
  'blindCheck.deletePreset': (presetId: string) => request('/blind-check/delete-preset', { presetId }),

  /**
   * 读取暗标预设提取可复用的招标文件。
   */
  'blindCheck.getTenderSources': () => request('/blind-check/get-tender-sources', {}),

  /**
   * 下载修复后的文档（Web 版适配）。
   */
  'blindCheck.saveFixedDocument': async () => {
    const token = getAccessToken();
    const projectId = await ensureProject();
    const res = await fetch(`${API_BASE}/blind-check/save-fixed-document`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        ...(token ? { Authorization: `Bearer ${token}` } : {}),
        ...(projectId ? { 'X-Project-Id': projectId } : {}),
      },
      body: '{}',
    });
    if (!res.ok || !res.headers.get('Content-Type')?.includes('wordprocessingml.document')) {
      await readResponse(res);
      throw new Error('服务器没有返回 Word 文档');
    }
    const url = URL.createObjectURL(await res.blob());
    const disposition = res.headers.get('Content-Disposition') || '';
    const encoded = disposition.match(/filename\*=UTF-8''([^;]+)/i)?.[1];
    const filename = encoded ? decodeURIComponent(encoded) : disposition.match(/filename="?([^";]+)"?/i)?.[1] || '修复后标书.docx';
    const link = document.createElement('a');
    link.href = url;
    link.download = filename;
    document.body.appendChild(link);
    link.click();
    link.remove();
    setTimeout(() => URL.revokeObjectURL(url), 30000);
    return { success: true, path: filename, message: '修复文档已下载' };
  },

  /**
   * 启动盲检（Web 版适配）。
   */
  'tasks.startBlindCheck': (payload: unknown) => request('/blind-check/start-check', payload || {}),

  /**
   * 启动盲检自动修复（Web 版适配）。
   *
   * 后端会校验修复是否引入新错误，有则拒绝交付并报错。
   */
  'tasks.startBlindCheckFix': (payload: unknown) => request('/blind-check/start-fix', payload || {}),

  /**
   * 从技术方案或本次上传的招标文件提取暗标预设。
   */
  'tasks.startBlindCheckPresetExtraction': (payload: { source: string; filePath?: string }) => request('/blind-check/start-preset-extraction', payload),

  /**
   * 从技术方案导入招标文件（Web 版适配）。
   *
   * 用户在技术方案里已经导入过招标文件，这里直接复用，
   * 不用让用户再传一遍。
   */
  'rejectionCheck.importTenderFromTechnicalPlan': () => request('/rejection-check/import-document', {
    role: 'tender',
    source: 'technical-plan',
  }),

  /**
   * 抽取招标文件的无效与废标项（Web 版适配）。
   */
  'tasks.startRejectionItemsExtraction': () => request('/rejection-check/extract', {}),

  /**
   * 启动废标项检查（Web 版适配）。
   */
  'tasks.startRejectionCheck': (payload: unknown) => request('/rejection-check/start-check', payload || {}),

  'tasks.startDuplicateAnalysis': (payload: { signature?: string }) =>
    request('/duplicate-check/analyze', { signature: payload?.signature }),

  'duplicateCheck.exportExcel': (payload: unknown) =>
    downloadCheckWorkbook('/duplicate-check/export-excel', '标书查重结果.xlsx', payload),

  /**
   * 保存生成配置（Web 版适配）。
   *
   * 桌面版的 saveGenerationConfig 是个大杂烩接口，
   * 每次只传一个字段（referenceKnowledgeDocumentIds / globalFactsMode / ...）。
   * Web 后端按字段拆成不同接口。
   */
  'technicalPlan.deliveryField': (payload: unknown) => request('/technical-plan/delivery-field', payload),
  'technicalPlan.fillDeliveryField': (payload: object) => request('/technical-plan/delivery-field', { ...payload, confirm: true }),
  'technicalPlan.reviewDelivery': (payload: unknown) => request('/technical-plan/review-delivery', payload),
  'technicalPlan.saveGenerationConfig': (payload: unknown) => {
    const p = (payload || {}) as Record<string, any>;
    // 统一走后端 save-generation-config：局部字段合并后回传完整配置，
    // 避免返回 {} 导致 TechnicalPlanHome 把 outlineMode 等写成 undefined 白屏。
    return request('/technical-plan/save-generation-config', p);
  },

  'tasks.resumeContentGeneration': (payload: { taskId: string }) => request('/content/resume', payload),

  /**
   * 正文生成（Web 版适配）。
   *
   * 桌面版 params 结构很大（generationOptions 里有 12 个字段），
   * Web 后端只需要其中一部分。这里做映射，把前端参数转成后端契约。
   */
  'tasks.startContentGeneration': (payload: unknown) => {
    const p = (payload || {}) as Record<string, any>;
    const options = (p.generationOptions || {}) as Record<string, any>;
    const word = (p.outlineWordControlSnapshot || p.wordControl || options.outlineWordControlSnapshot || {}) as Record<string, any>;

    const body: Record<string, unknown> = {
      force: Boolean(p.regenerate),
      resume: Boolean(p.resume),
      useSavedImageLayouts: true,
    };
    if (typeof p.targetItemId === 'string' && p.targetItemId) {
      body.nodeIds = [p.targetItemId];
      body.requirement = p.requirement;
    }

    // 字数：有全文总量时只传 totalWords，让服务端按叶子均分；不要再带 sectionWords 当每节目标。
    const totalWords = Number(p.totalWords ?? word.minimumWords ?? word.maximumWords ?? 0);
    const sectionWords = Number(p.targetWordsPerSection ?? word.sectionWords ?? 0);
    if (totalWords > 0) {
      body.totalWords = totalWords;
    } else if (sectionWords > 0) {
      body.targetWordsPerSection = sectionWords;
    }

    if (typeof options.imageQuantity === 'number') {
      const kinds = [];
      if (options.useMermaidImages) kinds.push('mermaid');
      if (options.useHtmlImages) kinds.push('htmlImage');
      if (options.useAiImages) kinds.push('aiImage');
      body.imageQuantityPercent = options.imageQuantity;
      body.enabledImageKinds = kinds;
      body.disableImages = options.imageQuantity <= 0 || kinds.length === 0;
    }
    if (typeof options.useKnowledge === 'boolean') body.disableKnowledge = !options.useKnowledge;

    return request('/content/generate', body);
  },

  // 产物下载：拼一个带 token 的直链，浏览器可以直接下载
  'assets.download': (assetId: string) => {
    const token = getAccessToken();
    const base = (import.meta as any).env?.VITE_API_BASE || '';
    return `${base}/api/assets/${encodeURIComponent(assetId)}/download?access_token=${encodeURIComponent(token)}`;
  },

  /**
   * Word 导出：走文档约定的 /export/word（同时后端也挂了 /export/export-word 别名）。
   * 返回桌面版 WordExportResult，并触发浏览器下载 .docx。
   */
  'export.exportWord': async (payload: unknown) => {
    const data = await request<Record<string, any>>('/export/word', payload || {});
    const assetId = String(data.assetId || '');
    const fileName = String(data.fileName || '技术方案.docx');
    const locked = Boolean(data.locked);
    const previewPages = typeof data.previewPages === 'number' && data.previewPages > 0 ? data.previewPages : undefined;
    const token = getAccessToken();
    const base = (import.meta as any).env?.VITE_API_BASE || '';
    let downloadUrl = '';
    if (!locked) {
      downloadUrl = String(data.downloadUrl || data.path || '');
      if (assetId) {
        downloadUrl = `${base}/api/assets/${encodeURIComponent(assetId)}/download?access_token=${encodeURIComponent(token)}`;
      } else if (downloadUrl && !/^https?:\/\//i.test(downloadUrl)) {
        const sep = downloadUrl.includes('?') ? '&' : '?';
        downloadUrl = `${base}${downloadUrl.startsWith('/') ? '' : '/'}${downloadUrl}${sep}access_token=${encodeURIComponent(token)}`;
      }
      if (!(payload as { checkOnly?: boolean })?.checkOnly && downloadUrl && typeof document !== 'undefined') {
        const link = document.createElement('a');
        link.href = downloadUrl;
        link.download = fileName;
        link.rel = 'noopener';
        document.body.appendChild(link);
        link.click();
        link.remove();
      }
    }

    const warnings = Array.isArray(data.warnings)
      ? data.warnings.map(String)
      : (data.warning ? [String(data.warning)] : undefined);

    return {
      success: data.success !== false,
      adjustment_failure_id: typeof data.adjustment_failure_id === "string" ? data.adjustment_failure_id : undefined,
      sectionIssues: data.sectionIssues,
      autoRepairError: typeof data.autoRepairError === 'string' ? data.autoRepairError : undefined,
      path: downloadUrl,
      message: String(data.message || 'Word 已导出'),
      warnings,
      assetId: assetId || undefined,
      fileName,
      downloadUrl: downloadUrl || undefined,
      locked,
      previewPages,
    };
  },

  /** 商业化运维与账户体系（T4.3 / T4.4）。 */
  'commercial.getAccount': (projectId?: unknown) => {
    const pid = typeof projectId === 'string' && projectId.trim() ? projectId.trim() : getProjectId();
    const q = pid ? `?projectId=${encodeURIComponent(pid)}` : '';
    return requestGet(`/commercial/account${q}`, { projectId: pid });
  },
  'commercial.updateConfig': (payload: unknown) => {
    const pid = getProjectId();
    return request('/commercial/config', payload || {}, { projectId: pid });
  },
  'commercial.recharge': (payload: unknown) => {
    const pid = getProjectId();
    return request('/commercial/recharge', payload || {}, { projectId: pid });
  },
  'commercial.unlockExport': (projectId?: unknown) => {
    const pid = typeof projectId === 'string' && projectId.trim() ? projectId.trim() : getProjectId();
    return request('/commercial/unlock-export', pid ? { projectId: pid } : {}, pid ? { projectId: pid } : undefined);
  },
  'commercial.listAssistOrders': (status?: unknown) => {
    const s = typeof status === 'string' && status.trim() ? `?status=${encodeURIComponent(status.trim())}` : '';
    return requestGet(`/commercial/assist-orders${s}`, { projectId: getProjectId() });
  },
  'commercial.createAssistOrder': (payload: unknown) => {
    const pid = getProjectId();
    return request('/commercial/assist-orders', payload || {}, { projectId: pid });
  },
  'commercial.updateAssistOrder': (orderId: unknown, payload: unknown) => {
    const id = typeof orderId === 'string' ? orderId.trim() : '';
    return request(`/commercial/assist-orders/${encodeURIComponent(id)}/update`, payload || {}, { projectId: getProjectId() });
  },
  'commercial.getSmtp': () => requestGet('/commercial/smtp', { projectId: getProjectId() }),
  'commercial.saveSmtp': (payload: unknown) => request('/commercial/smtp', payload || {}, { projectId: getProjectId() }),
  'commercial.testSmtp': (recipientEmail: unknown) =>
    request('/commercial/smtp/test', { recipientEmail: typeof recipientEmail === 'string' ? recipientEmail : '' }, { projectId: getProjectId() }),
  'commercial.deliverEmail': (payload: unknown) => {
    const pid = getProjectId();
    return request('/commercial/deliver-email', payload || {}, pid ? { projectId: pid } : undefined);
  },
  'commercial.listEmailLogs': (projectId?: unknown) => {
    const pid = typeof projectId === 'string' && projectId.trim() ? projectId.trim() : getProjectId();
    const q = pid ? `?projectId=${encodeURIComponent(pid)}` : '';
    return requestGet(`/commercial/email-logs${q}`, { projectId: pid });
  },

  /** Web：打开/再次下载导出文件（path 通常是带 token 的下载 URL）。 */
  'export.openFile': async (filePath: unknown) => {
    const url = typeof filePath === 'string' ? filePath.trim() : '';
    if (!url) {
      throw new BridgeError('INVALID_ARGUMENT', '缺少文件路径');
    }
    if (typeof window !== 'undefined') {
      window.open(url, '_blank', 'noopener,noreferrer');
    }
    return { success: true };
  },
};

const aiHttpErrorListeners = new Set<(error: AiHttpErrorPayload) => void>();

async function requestAI(path: string, payload: ChatCompletionRequest) {
  try {
    return await request(path, payload);
  } catch (error) {
    if (error instanceof BridgeError && error.detail && typeof error.detail === 'object') {
      const detail = error.detail as AiHttpErrorPayload;
      if (detail.source === 'text-model' && Number.isInteger(detail.status) && typeof detail.body === 'string') {
        aiHttpErrorListeners.forEach((listener) => listener(detail));
      }
    }
    throw error;
  }
}

function buildNamespace(ns: string): any {
  return new Proxy(
    {},
    {
      get(_t, prop: string) {
        if (typeof prop !== 'string') return undefined;

        if (ns === 'ai' && prop === 'onHttpError') {
          return (callback: (error: AiHttpErrorPayload) => void) => {
            aiHttpErrorListeners.add(callback);
            return () => { aiHttpErrorListeners.delete(callback); };
          };
        }

        // 命名空间级本地实现优先（如 assets.download 返回直链）
        const nsLocalKey = `${ns}.${prop}`;
        if (nsLocalKey in NS_LOCAL) {
          const impl = NS_LOCAL[nsLocalKey];
          return (...args: unknown[]) => Promise.resolve(impl(...args));
        }

        // file.getPathForFile：同步返回伪路径，后台上传。
        //
        // 这是 Web 版最关键的一处兼容：
        // 桌面版返回本地绝对路径（同步），前端 12 处调用都按同步用。
        // Web 版返回 upload://<id>，同时后台上传，
        // 服务端在业务接口被调用时解析这个伪路径。
        if (ns === 'file' && prop === 'getPathForFile') {
          return (file: File): string => {
            if (!file) return '';
            // 已经上传过的文件（同一 File 对象）复用
            const existing = uploadedFiles.get(file);
            if (existing) return existing;
            const pseudo = enqueueUpload(file);
            uploadedFiles.set(file, pseudo);
            rememberDuplicateSelection(file, pseudo);
            return pseudo;
          };
        }

        // 事件订阅
        if (/^on[A-Z]/.test(prop)) {
          const key = `${ns}.${prop}`;
          const topic = EVENT_TOPIC[key];
          if (!topic) {
            // 未映射的事件：返回空取消函数，前端不会崩
            return () => () => {};
          }
          return (cb: Listener) => subscribe(topic, (data) => {
            if (key === 'tasks.onTaskEvent' && data?.projectId && data.projectId !== getProjectId()) return;
            cb(data);
          });
        }

        return (...args: unknown[]) => {
          const key = `${ns}.${prop}`;
          const names = POSITIONAL_ARGS[key];

          let body: unknown;
          if (names) {
            // 显式映射：位置参数 → 命名参数
            const obj: Record<string, unknown> = {};
            names.forEach((name, i) => {
              if (i < args.length && args[i] !== undefined) obj[name] = args[i];
            });
            body = obj;
          } else if (args.length === 0) {
            body = {};
          } else if (args.length === 1) {
            // 单参数：对象直接用，基本类型包一层（后端 Bind 需要对象）
            body = typeof args[0] === 'object' && args[0] !== null && !Array.isArray(args[0])
              ? args[0]
              : { value: args[0] };
          } else {
            body = args;
          }

          return request(`/${kebab(ns)}/${kebab(prop)}`, body);
        };
      },
    },
  );
}

// ---------- 组装 ----------

/**
 * 位置参数 → 命名参数映射。
 *
 * 桌面版有些方法签名是「多个位置参数」（如 uploadDocuments(folderId, paths)），
 * 通用 bridge 会把多参数包成数组 [folderId, paths] 发出去，
 * 后端期望的是 { folderId, filePaths }。
 *
 * 这里显式声明转换规则。
 */
const POSITIONAL_ARGS: Record<string, string[]> = {
  'autoConfirmation.setEnabled': ['enabled'],
  'storage.clean': ['groupId'],
  /**
   * 单参数方法必须显式声明字段名。
   *
   * 通用逻辑会把单参数包成 { value: x }，但后端 Bind 的是
   * 具名字段（step / nodeId / sectionId ...），拿不到值就报
   * 「步骤不能为空」这类错误。这类问题只在真点界面时暴露，
   * 类型检查和单测都发现不了。
   */
  'technicalPlan.updateStep': ['step'],
  'feasibilityReport.updateStep': ['step'],
  'technicalPlan.selectBidSection': ['sectionId'],
  'technicalPlan.readTenderSourceMarkdown': ['sourceId'],
  'technicalPlan.removeTenderDocument': ['sourceId'],
  'technicalPlan.saveGlobalFacts': ['globalFacts'],
  'technicalPlan.saveResolvedConsistencyIssues': ['resolved', 'documentId'],
  'technicalPlan.saveSectionContent': ['nodeId', 'content'],
  'knowledgeBase.createFolder': ['name'],
  'knowledgeBase.renameFolder': ['folderId', 'name'],
  'knowledgeBase.reorderFolder': ['draggedFolderId', 'targetFolderId', 'position'],
  'knowledgeBase.deleteFolder': ['folderId'],
  'knowledgeBase.deleteDocument': ['documentId'],
  'knowledgeBase.moveDocument': ['documentId', 'targetFolderId', 'targetDocumentId', 'position'],
  'knowledgeBase.retryDocument': ['documentId'],
  'knowledgeBase.startMatching': ['documentId', 'batchSize'],
  'knowledgeBase.readMarkdown': ['documentId'],
  'knowledgeBase.readItems': ['documentId'],
  'knowledgeBase.readAnalysis': ['documentId'],
  'blindCheck.importFile': ['path'],
  'blindCheck.selectPreset': ['presetId'],
  'blindCheck.setUseCredentialWords': ['enabled'],
  'blindCheck.saveFixRules': ['rules'],
  'rejectionCheck.removeDocument': ['role', 'documentId'],
};

const nsCache = new Map<string, any>();

export const bridge = new Proxy(
  {},
  {
    get(_t, prop: string) {
      if (prop === 'appName') return 'milobid';
      if (prop === 'platform') return 'web';

      // ROOT 层本地实现
      if (prop in ROOT_LOCAL) {
        return (...args: unknown[]) => Promise.resolve((ROOT_LOCAL[prop] as any)(...args));
      }
      // ROOT 层走 HTTP
      if (prop in ROOT_METHOD_PATH) {
        return (...args: unknown[]) => request(ROOT_METHOD_PATH[prop], args[0] ?? {});
      }
      // ROOT 层事件（全部砍掉，返回空订阅）
      if (/^on[A-Z]/.test(prop)) {
        return () => () => {};
      }

      // 不存在的命名空间返回 undefined，让前端走「可选能力缺失」分支
      if (OMITTED_NAMESPACES.has(prop)) return undefined;

      if (!nsCache.has(prop)) nsCache.set(prop, buildNamespace(prop));
      return nsCache.get(prop);
    },
  },
);

/** 供 main.tsx 判断是否已挂载 */
export const isWebBridge = true;

// Short-lived requests have no background task record (Word, charts, imports).
const operations = new Map<string, WebProjectTaskStatus & { project: string }>();
let operationId = 0;
export function beginOperation(title: string, project = getProjectId(), wordRequestId?: string) {
  const taskId = `request-${++operationId}`;
  operations.set(taskId, { taskId, type: 'request', status: 'running', message: title, project, startedAt: new Date().toISOString() });
  window.dispatchEvent(new Event('milobid-operations'));
  const unsubscribe = wordRequestId ? window.milobid.export.onWordExportProgress(event => {
    const current = operations.get(taskId);
    if (!current || event.requestId !== wordRequestId) return;
    operations.set(taskId, { ...current, progress: event.progress, message: event.message || title });
    window.dispatchEvent(new Event('milobid-operations'));
  }) : undefined;
  return () => {
    unsubscribe?.();
    operations.delete(taskId);
    window.dispatchEvent(new Event('milobid-operations'));
  };
}
export function webOperations(project: string) {
  return Array.from(operations.values()).filter(item => item.project === project);
}

function operationTitle(path: string) {
  if (path === '/export/word') return '合成 Word 检查稿';
  if (/^\/charts\/.*(generate|render|init|export|preview)/.test(path)) return '生成施工图件';
  if (path.startsWith('/tasks/start-') || /\/(start-check|start-fix|extract|start-preset-extraction|analyze)$/.test(path)) return '提交任务';
  if (path.includes('/import-') || path.includes('/upload-')) return '读取并解析文件';
  if (path.includes('preview-word')) return '生成排版预览';
  return '';
}
