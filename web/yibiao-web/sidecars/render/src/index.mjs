/**
 * 渲染 Sidecar：把 Mermaid 源码 / HTML 片段转成 PNG。
 *
 * 为什么单独一个进程：
 *   Go 没有等价能力。浏览器渲染是唯一能保证「所见即所得」的方式。
 *   桌面版用隐藏 BrowserWindow 做这件事（localImageRenderService.cjs），
 *   Web 版用 Playwright + headless Chromium。
 *
 * 复用的浏览器：
 *   与 dev 环境已装的 chromium 共用（PLAYWRIGHT_BROWSERS_PATH）。
 *   生产镜像里也需要装（见 deploy/Dockerfile.dev）。
 *
 * 接口：
 *   POST /render/mermaid  { code, width?, theme? }  → { png: base64, width, height }
 *   POST /render/html     { html, width?, height?, frameSize?, checkLayout? }
 *                         → { png?: base64, width, height, layoutIssues?: string[] }
 *   GET  /health
 */

import { createServer } from 'node:http';
import { chromium } from 'playwright';
import fs from 'node:fs/promises';
import path from 'node:path';
import { renderWordChrome } from './word-chrome.mjs';

const PORT = Number(process.env.RENDER_PORT || 7071);
const HOST = process.env.RENDER_HOST || '127.0.0.1';
const INTERNAL_TOKEN = process.env.AGENT_INTERNAL_TOKEN || '';
// Mermaid 脚本路径（从 client 的 node_modules 读）
const MERMAID_SCRIPT =
  process.env.MERMAID_SCRIPT || '/workspace/client/node_modules/mermaid/dist/mermaid.min.js';
const HTML_FRAME_WIDTH = 1240;
const HTML_FRAME_HEIGHTS = Object.freeze({ square: 1240, wide: 827, tall: 1653, panorama: 698 });
const HTML_FRAME_PADDING = 40;
const HTML_MIN_FONT_SIZE = 24;
const HTML_LAYOUT_ISSUE_LIMIT = 12;

/** 浏览器实例：全局复用，避免每次渲染都启动 */
let browser = null;
/** 并发控制：同时最多 2 个渲染（每页约 100MB 内存） */
const MAX_CONCURRENT = Number(process.env.RENDER_CONCURRENCY || 2);
let running = 0;
const waiting = [];

function log(...args) {
  console.log('[render]', ...args);
}

// ---------- 浏览器管理 ----------

async function getBrowser() {
  if (browser && browser.isConnected()) return browser;

  log('启动 Chromium…');
  browser = await chromium.launch({
    args: [
      '--no-sandbox',
      '--disable-dev-shm-usage',
      '--disable-gpu',
      '--font-render-hinting=none',
    ],
  });

  browser.on('disconnected', () => {
    log('Chromium 已断开');
    browser = null;
  });

  return browser;
}

/** 信号量：限制并发渲染数 */
async function acquire() {
  if (running < MAX_CONCURRENT) {
    running++;
    return;
  }
  await new Promise((resolve) => waiting.push(resolve));
  running++;
}

function release() {
  running--;
  const next = waiting.shift();
  if (next) next();
}

// ---------- 渲染实现 ----------

/**
 * Mermaid 转 PNG。
 *
 * 做法：
 *   1. 打开空白页
 *   2. 注入 mermaid 脚本
 *   3. 调用 mermaid.render 拿 SVG
 *   4. 把 SVG 放进页面，按实际尺寸截图
 *
 * 关键：必须用真实浏览器渲染，因为 Mermaid 依赖 DOM 测量文字尺寸
 * 来计算节点大小。纯 SVG 生成器算不准中文宽度。
 */
async function renderMermaid(code, opts = {}) {
  const { theme = 'default', scale = 2, maxAspectRatio = 0 } = opts;

  const b = await getBrowser();
  const page = await b.newPage({
    viewport: { width: 1200, height: 800 },
    deviceScaleFactor: scale,
  });

  try {
    // 读取 mermaid 脚本内容，直接注入（避免 file:// 跨域）
    let scriptContent;
    try {
      scriptContent = await fs.readFile(MERMAID_SCRIPT, 'utf-8');
    } catch (e) {
      throw new Error(`读取 mermaid 脚本失败: ${e.message}`);
    }

    await page.setContent('<!doctype html><html><head><meta charset="utf-8"></head><body></body></html>');
    await page.addScriptTag({ content: scriptContent });

    // 在页面里渲染
    const result = await page.evaluate(
      async ({ code, theme, maxAspectRatio }) => {
        try {
          window.mermaid = window.mermaid || {};
          window.mermaid.initialize({
            startOnLoad: false,
            theme,
            securityLevel: 'strict',
            // 中文字体
            fontFamily: '"Noto Sans CJK SC", "Microsoft YaHei", sans-serif',
            // 让 Mermaid 自己收紧布局：
            //   nodeSpacing/rankSpacing 调小能让宽图变紧凑
            flowchart: {
              nodeSpacing: 30,
              rankSpacing: 40,
              curve: 'basis',
              // 关键：htmlLabels 关闭时用 SVG text，尺寸更好算
              htmlLabels: true,
              // useMaxWidth 让图自适应容器宽度而不是无限铺开
              useMaxWidth: true,
            },
          });

          const id = 'm' + Date.now();
          const { svg } = await window.mermaid.render(id, code);

          // 把 SVG 插进页面，便于测量
          const host = document.createElement('div');
          host.id = 'host';
          host.style.cssText = 'display:inline-block;padding:16px;background:#fff;';
          host.innerHTML = svg;
          document.body.style.margin = '0';
          document.body.appendChild(host);

          // 等字体加载
          await document.fonts.ready;

          const svgEl = host.querySelector('svg');
          if (!svgEl) return { ok: false, error: '渲染后没有 SVG' };

          // 移除固定宽高，让它自适应内容（否则可能被裁切）
          const vb = (svgEl.getAttribute('viewBox') || '').split(/[\s,]+/).map(Number);
          let w = vb[2] || parseFloat(svgEl.getAttribute('width')) || 800;
          let h = vb[3] || parseFloat(svgEl.getAttribute('height')) || 600;

          svgEl.removeAttribute('width');
          svgEl.removeAttribute('height');
          svgEl.style.width = w + 'px';
          svgEl.style.height = h + 'px';
          svgEl.style.maxWidth = 'none';

          // 宽高比检查：只报告，不改图。
          //
          // **为什么不在这一步硬改**：
          //   压缩或拉伸会让图形失真、文字变形。
          //   正确的地方是**生成 Mermaid 源码时**就控制节点数量和方向：
          //     - 节点太多 → 拆成两张图
          //     - 横向过宽 → 改用 graph LR（横向布局反而更紧凑）
          //   这一步只负责把数据回传，让上层决定要不要重画。
          const aspect = w / h;

          return {
            ok: true,
            width: Math.ceil(w) + 32,
            height: Math.ceil(h) + 32,
            aspectRatio: Math.round(aspect * 100) / 100,
            tooWide: maxAspectRatio > 0 && aspect > maxAspectRatio,
          };
        } catch (e) {
          return { ok: false, error: e?.message || String(e) };
        }
      },
      { code, theme, maxAspectRatio },
    );

    if (!result.ok) {
      throw new Error(result.error || 'Mermaid 渲染失败');
    }

    const el = await page.$('#host');
    if (!el) throw new Error('找不到渲染容器');

    const png = await el.screenshot({ type: 'png', omitBackground: false });

    log(`mermaid 尺寸 ${result.width}x${result.height} 宽高比 ${result.aspectRatio}${result.tooWide ? ' ⚠️ 过宽' : ''}`);

    return {
      png: png.toString('base64'),
      width: result.width,
      height: result.height,
      aspectRatio: result.aspectRatio,
      tooWide: result.tooWide,
      mimeType: 'image/png',
    };
  } finally {
    await page.close().catch(() => {});
  }
}

/**
 * HTML 转 PNG。
 *
 * 用途：Agent 生成 HTML 片段（如组织架构图、流程图），转成图片插入 Word。
 * 桌面版支持这种方式，因为它比 AI 生图更精确（数据来自正文）。
 */
async function renderHTML(html, opts = {}) {
  const { width = 900, height = 0, scale = 2, backgroundColor = '#ffffff', staticDocument = false } = opts;

  const b = await getBrowser();
  const page = await b.newPage({
    viewport: { width: Number(width) || 900, height: Number(height) || 600 },
    deviceScaleFactor: scale,
    ...(staticDocument && { javaScriptEnabled: false, serviceWorkers: 'block' }),
  });

  try {
    // 包一层基础样式，保证中文渲染正常
    const wrapped = `<!doctype html><html><head><meta charset="utf-8">
<style>
  * { box-sizing: border-box; }
  body {
    margin: 0;
    padding: 16px;
    background: ${backgroundColor};
    font-family: "Noto Sans CJK SC", "Microsoft YaHei", -apple-system, sans-serif;
    font-size: 14px;
    color: #1c2536;
    -webkit-font-smoothing: antialiased;
  }
  table { border-collapse: collapse; }
  th, td { border: 1px solid #dcdff6; padding: 6px 10px; }
</style>
</head><body>${html}</body></html>`;

    if (staticDocument) {
      await page.route('**/*', (route) => route.abort());
    }
    await page.setContent(staticDocument ? html : wrapped, { waitUntil: 'networkidle' });
    await page.evaluate(() => document.fonts.ready);

    // 自动高度：量 body 实际高度
    const actualHeight = await page.evaluate(() => {
      const body = document.body;
      return Math.max(body.scrollHeight, body.offsetHeight, 100);
    });

    if (!height) {
      await page.setViewportSize({
        width: Number(width) || 900,
        height: Math.min(actualHeight + 8, 8000),
      });
    }

    const png = await page.screenshot({
      type: 'png',
      fullPage: !height,
      clip: height ? { x: 0, y: 0, width: Number(width), height: Number(height) } : undefined,
    });

    return {
      png: png.toString('base64'),
      width: Number(width) || 900,
      height: height || actualHeight + 8,
      mimeType: 'image/png',
    };
  } finally {
    await page.close().catch(() => {});
  }
}

// The fixed canvas follows the desktop renderer. Keep body as the layout root so
// a diagram's flex or grid rules apply to its original children.
function setHTMLFrame({ width, height, padding }) {
  const style = document.createElement('style');
  style.textContent = `
    html { background: #ffffff; font-family: "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; }
    *, *::before, *::after { box-sizing: border-box; }
    img, svg, canvas, video { max-width: 100%; height: auto; }
  `;
  document.head.prepend(style);
  for (const element of [document.documentElement, document.body]) {
    for (const property of ['width', 'min-width', 'max-width']) {
      element.style.setProperty(property, `${width}px`, 'important');
    }
    for (const property of ['height', 'min-height', 'max-height']) {
      element.style.setProperty(property, `${height}px`, 'important');
    }
    element.style.setProperty('margin', '0', 'important');
    element.style.setProperty('padding', element === document.body ? `${padding}px` : '0', 'important');
    element.style.setProperty('overflow', 'visible', 'important');
    element.style.setProperty('box-sizing', 'border-box', 'important');
  }
}

// Inspect actual Chromium text and element bounds, using the desktop thresholds.
function inspectHTMLFrame({ minimumFontSize, issueLimit }) {
  const root = document.body;
  if (!root) return ['未找到截图画布'];

  const issues = new Set();
  const addIssue = issue => {
    if (issues.size < issueLimit) issues.add(issue);
  };
  const styles = new Map();
  const styleOf = element => {
    if (!styles.has(element)) styles.set(element, getComputedStyle(element));
    return styles.get(element);
  };
  const visible = element => {
    const style = styleOf(element);
    return style.display !== 'none' && style.visibility !== 'hidden' && Number(style.opacity) > 0;
  };
  const label = element => {
    const classes = (element.getAttribute('class') || '').trim().split(/\s+/).filter(Boolean).slice(0, 2);
    return [element.localName, ...classes].join('.');
  };
  const related = (left, right) => left.contains(right) || right.contains(left);
  const isOutsideX = (rect, bounds) => rect.left < bounds.left - 1 || rect.right > bounds.right + 1;
  const isOutsideY = (rect, bounds) => rect.top < bounds.top - 1 || rect.bottom > bounds.bottom + 1;
  const canvas = root.getBoundingClientRect();
  const padding = styleOf(root);
  const frame = {
    left: canvas.left + parseFloat(padding.paddingLeft),
    right: canvas.right - parseFloat(padding.paddingRight),
    top: canvas.top + parseFloat(padding.paddingTop),
    bottom: canvas.bottom - parseFloat(padding.paddingBottom),
  };
  const media = 'img,svg,canvas,video';
  const clipping = new Set(['hidden', 'clip', 'scroll', 'auto']);
  const ignored = new Set(['script', 'style', 'noscript']);
  const entries = [];
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
  for (let node = walker.nextNode(); node; node = walker.nextNode()) {
    const element = node.parentElement;
    if (!node.nodeValue.trim() || !element || ignored.has(element.localName) || !visible(element)) continue;
    const range = document.createRange();
    range.selectNodeContents(node);
    const rects = Array.from(range.getClientRects()).filter(rect => rect.width > 0 && rect.height > 0);
    if (rects.length) {
      entries.push({
        element, rects,
        top: rects.reduce((top, rect) => Math.min(top, rect.top), Infinity),
        bottom: rects.reduce((bottom, rect) => Math.max(bottom, rect.bottom), -Infinity),
      });
    }
  }

  for (const { element, rects } of entries) {
    const fontSize = parseFloat(styleOf(element).fontSize);
    if (fontSize > 0 && fontSize < minimumFontSize) {
      addIssue(`文字字号过小：${label(element)} 为 ${fontSize}px，至少需要 ${minimumFontSize}px`);
    }
    if (rects.some(rect => isOutsideX(rect, frame) || isOutsideY(rect, frame))) {
      addIssue(`文字超出截图画布：${label(element)}`);
    }
    for (let ancestor = element; ancestor && ancestor !== root.parentElement; ancestor = ancestor.parentElement) {
      const { transform, position, overflowX, overflowY, textOverflow } = styleOf(ancestor);
      if (transform !== 'none') {
        const matrix = new DOMMatrixReadOnly(transform);
        if (Math.abs(matrix.a - 1) > 0.01 || Math.abs(matrix.d - 1) > 0.01 ||
            Math.abs(matrix.b) > 0.01 || Math.abs(matrix.c) > 0.01) {
          addIssue(`文字存在旋转、倒置、镜像或缩放变形：${label(ancestor)}`);
        }
      }
      if (position === 'fixed' || position === 'sticky') {
        addIssue(`文字使用固定或粘性定位，截图布局不稳定：${label(ancestor)}`);
      }
      if (clipping.has(overflowX) || clipping.has(overflowY)) {
        const bounds = ancestor.getBoundingClientRect();
        if (rects.some(rect => (clipping.has(overflowX) && isOutsideX(rect, bounds)) ||
            (clipping.has(overflowY) && isOutsideY(rect, bounds)))) {
          addIssue(`文字被容器裁切：${label(ancestor)}`);
        }
      }
      if (textOverflow === 'ellipsis' && ancestor.scrollWidth > ancestor.clientWidth + 1) {
        addIssue(`文字被省略截断：${label(ancestor)}`);
      }
    }
    const rect = rects[0];
    const y = rect.top + rect.height / 2;
    for (const offset of [rect.width / 2, Math.min(3, rect.width / 2)]) {
      const x = rect.left + offset;
      if (x < frame.left || x > frame.right || y < frame.top || y > frame.bottom) continue;
      const top = document.elementsFromPoint(x, y).find(node => node !== root && node !== root.parentElement);
      if (!top || related(top, element) || !visible(top)) continue;
      const { backgroundColor, backgroundImage } = styleOf(top);
      if (backgroundImage !== 'none' || !/^rgba\([^)]*,\s*0\)$/.test(backgroundColor) || top.matches(media)) {
        addIssue(`文字被前景元素遮挡：${label(element)} 被 ${label(top)} 覆盖`);
        break;
      }
    }
  }
  const overlap = (left, right) => {
    const width = Math.max(0, Math.min(left.right, right.right) - Math.max(left.left, right.left));
    const height = Math.max(0, Math.min(left.bottom, right.bottom) - Math.max(left.top, right.top));
    return width * height >= Math.max(8, Math.min(left.width * left.height, right.width * right.height) * 0.2);
  };
  entries.sort((left, right) => left.top - right.top);
  for (const [index, left] of entries.entries()) {
    if (issues.size === issueLimit) break;
    for (let next = index + 1; next < entries.length; next++) {
      const right = entries[next];
      if (right.top >= left.bottom || issues.size === issueLimit) break;
      if (!related(left.element, right.element) && left.rects.some(a => right.rects.some(b => overlap(a, b)))) {
        addIssue(`文字内容发生重叠：${label(left.element)} 与 ${label(right.element)}`);
      }
    }
  }
  for (const element of root.querySelectorAll('*')) {
    if (!visible(element)) continue;
    const rect = element.getBoundingClientRect();
    if (rect.width > 0 && rect.height > 0 && (isOutsideX(rect, frame) || isOutsideY(rect, frame))) {
      addIssue(`元素超出画布内容区域：${label(element)}`);
    }
  }
  if (!entries.length && !root.querySelector(media)) addIssue('截图画布没有可见内容');
  return [...issues];
}

async function renderHTMLFrame(html, frameSize, checkLayout, response) {
  const width = HTML_FRAME_WIDTH;
  const height = HTML_FRAME_HEIGHTS[frameSize];
  const browser = await getBrowser();
  const page = await browser.newPage({
    viewport: { width, height },
    deviceScaleFactor: 2,
    javaScriptEnabled: false,
    serviceWorkers: 'block',
  });
  const close = () => page.close().catch(() => {});
  response.once('close', close);
  try {
    if (response.destroyed) throw new Error('已取消 HTML 转图');
    await page.route('**/*', route => route.abort());
    await page.setContent(html, { waitUntil: 'load' });
    await page.evaluate(setHTMLFrame, { width, height, padding: HTML_FRAME_PADDING });
    await page.evaluate(() => document.fonts.ready);
    const layoutIssues = checkLayout
      ? await page.evaluate(inspectHTMLFrame, { minimumFontSize: HTML_MIN_FONT_SIZE, issueLimit: HTML_LAYOUT_ISSUE_LIMIT })
      : [];
    if (layoutIssues.length) return { width, height, layoutIssues };

    const png = await page.screenshot({ type: 'png', animations: 'disabled', scale: 'device' });
    return { png: png.toString('base64'), width, height, mimeType: 'image/png', layoutIssues };
  } finally {
    response.off('close', close);
    await close();
  }
}

// Inject only the packaged measurement code and keep the document off the network.
const DOCUMENT_LAYOUT_BUNDLE = process.env.DOCUMENT_LAYOUT_BUNDLE || path.join(import.meta.dirname, 'word-layout.js');

async function inspectWordLayout(input, response) {
  const bundle = await fs.readFile(DOCUMENT_LAYOUT_BUNDLE, 'utf8');
  const chromium = await getBrowser();
  const page = await chromium.newPage();
  const close = () => page.close().catch(() => {});
  response.once('close', close);
  try {
    if (response.destroyed) throw new Error('已取消格式自检');
    await page.route('**/*', route => route.abort());
    await page.addScriptTag({ content: bundle, type: 'module' });
    await page.waitForFunction(() => typeof globalThis.inspectWordLayout === 'function');
    return await page.evaluate(input => globalThis.inspectWordLayout(input), input);
  } finally {
    response.off('close', close);
    await close();
  }
}

// ---------- HTTP 服务 ----------

function json(res, status, body) {
  const payload = JSON.stringify(body);
  res.writeHead(status, {
    'Content-Type': 'application/json; charset=utf-8',
    'Content-Length': Buffer.byteLength(payload),
  });
  res.end(payload);
}

async function readBody(req, limit = 4 * 1024 * 1024) {
  const chunks = [];
  let size = 0;
  for await (const chunk of req) {
    size += chunk.length;
    if (size > limit) throw new Error('请求体过大');
    chunks.push(chunk);
  }
  if (!chunks.length) return {};
  return JSON.parse(Buffer.concat(chunks).toString('utf8'));
}

function authorized(req) {
  if (!INTERNAL_TOKEN) return true;
  return (req.headers.authorization || '') === `Bearer ${INTERNAL_TOKEN}`;
}

const server = createServer(async (req, res) => {
  const url = new URL(req.url || '/', `http://${HOST}`);

  try {
    if (url.pathname === '/health') {
      return json(res, 200, {
        status: 'ok',
        browser: Boolean(browser && browser.isConnected()),
        running,
        queued: waiting.length,
      });
    }

    if (!authorized(req)) {
      return json(res, 401, { ok: false, error: { code: 'UNAUTHORIZED', message: '内部令牌无效' } });
    }

    if (req.method === 'POST' && url.pathname === '/render/word-chrome') {
      const { page } = await readBody(req);
      if (!page || typeof page !== 'object' || Array.isArray(page)) {
        return json(res, 400, { ok: false, error: { code: 'INVALID_ARGUMENT', message: '缺少页眉页脚配置' } });
      }
      await acquire();
      try {
        if (res.destroyed) return;
        const out = await renderWordChrome(page, renderHTML);
        return json(res, 200, { ok: true, data: out });
      } finally {
        release();
      }
    }

    if (req.method === 'POST' && url.pathname === '/render/word-layout') {
      const body = await readBody(req, 145 * 1024 * 1024);
      if (typeof body.docx !== 'string' || !body.docx || !Array.isArray(body.sources)) {
        return json(res, 400, { ok: false, error: { code: 'INVALID_ARGUMENT', message: '缺少自检 Word 文档或定位信息' } });
      }
      await acquire();
      try {
        if (res.destroyed) return;
        const out = await inspectWordLayout(body, res);
        return json(res, 200, { ok: true, data: out });
      } finally {
        release();
      }
    }

    if (req.method === 'POST' && url.pathname === '/render/mermaid') {
      const body = await readBody(req);
      if (!body.code || typeof body.code !== 'string') {
        return json(res, 400, { ok: false, error: { code: 'INVALID_ARGUMENT', message: '缺少 code' } });
      }

      await acquire();
      try {
        const out = await renderMermaid(body.code, {
          theme: body.theme || 'default',
          scale: body.scale || 2,
          maxAspectRatio: body.maxAspectRatio || 0,
        });
        log(`mermaid 渲染完成 ${out.width}x${out.height}`);
        return json(res, 200, { ok: true, data: out });
      } finally {
        release();
      }
    }

    if (req.method === 'POST' && url.pathname === '/render/html') {
      const body = await readBody(req);
      if (!body.html || typeof body.html !== 'string') {
        return json(res, 400, { ok: false, error: { code: 'INVALID_ARGUMENT', message: '缺少 html' } });
      }
      const frameSize = body.frameSize ?? (body.checkLayout === true ? 'wide' : undefined);
      if (frameSize !== undefined && (typeof frameSize !== 'string' || !Object.hasOwn(HTML_FRAME_HEIGHTS, frameSize))) {
        return json(res, 400, { ok: false, error: { code: 'INVALID_ARGUMENT', message: 'HTML 图片画框需使用 square、wide、tall 或 panorama' } });
      }

      await acquire();
      try {
        if (res.destroyed) return;
        const out = frameSize
          ? await renderHTMLFrame(body.html, frameSize, body.checkLayout === true, res)
          : await renderHTML(body.html, {
            width: body.width,
            height: body.height,
            scale: body.scale || 2,
            backgroundColor: body.backgroundColor,
            staticDocument: body.static === true,
          });
        log(`html 渲染完成 ${out.width}x${out.height}`);
        if (res.destroyed) return;
        return json(res, 200, { ok: true, data: out });
      } finally {
        release();
      }
    }

    return json(res, 404, { ok: false, error: { code: 'NOT_FOUND', message: `未实现: ${url.pathname}` } });
  } catch (error) {
    if (res.destroyed) return;
    log('请求异常:', error?.message);
    if (!res.headersSent) {
      return json(res, 500, {
        ok: false,
        error: { code: 'RENDER_FAILED', message: error?.message || '渲染失败' },
      });
    }
    try {
      res.end();
    } catch {
      /* 忽略 */
    }
  }
});

server.listen(PORT, HOST, () => {
  log(`渲染 Sidecar 已启动 http://${HOST}:${server.address().port}`);
  log(`并发上限: ${MAX_CONCURRENT}`);
  log(`Mermaid 脚本: ${MERMAID_SCRIPT}`);
});

process.on('SIGTERM', shutdown);
process.on('SIGINT', shutdown);

async function shutdown() {
  log('退出中…');
  if (browser) {
    await browser.close().catch(() => {});
  }
  server.close(() => process.exit(0));
  setTimeout(() => process.exit(0), 3000);
}
