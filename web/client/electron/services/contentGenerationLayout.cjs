const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { analyzeLayout } = require('../shared/contentLayoutAnalysis.cjs');
const { removeTemporaryDir } = require('../utils/forceRemove.cjs');

// 独立隐藏窗口完成布局，不依赖用户打开正文页面，也不加载外部网页。
async function runLayoutWindow(expression, signal) {
  const { BrowserWindow } = require('electron');
  signal.throwIfAborted();
  const window = new BrowserWindow({ show: false, webPreferences: {
    preload: path.join(__dirname, 'wordLayoutPreload.cjs'), sandbox: false,
    nodeIntegration: false, contextIsolation: true, backgroundThrottling: false,
  } });
  const close = () => { if (!window.isDestroyed()) window.destroy(); };
  signal.addEventListener('abort', close, { once: true });
  try {
    await window.loadURL('data:text/html;charset=utf-8,<html><body></body></html>');
    const layout = await window.webContents.executeJavaScript(expression);
    signal.throwIfAborted();
    return layout;
  } catch (error) {
    signal.throwIfAborted();
    throw error;
  } finally {
    signal.removeEventListener('abort', close);
    close();
  }
}

function readWordLayout(file, signal) {
  return runLayoutWindow(`window.wordLayout.read(${JSON.stringify(file)})`, signal);
}

/** 整本导出目录测量：页数、各页显示页码，以及目录书签所在的物理页序号。 */
function readWordPageAnchors(file, prefix, signal) {
  return runLayoutWindow(`window.wordLayout.readAnchors(${JSON.stringify(file)}, ${JSON.stringify(prefix)})`, signal);
}

// 只执行当前程序检查；补写提示词由正文主会话续接，提交后再调用一次复查。
async function runContentLayoutCheck({ exporter, snapshot, result, signal, layout, onActivity,
  layoutDocument = readWordLayout }) {
  if (!layout.get()) layout.save({ status: 'checking', jobs: [], completed_section_ids: [], failures: {}, failed_gaps: [], remaining_gaps: [] });
  const state = layout.get();
  if (state.status === 'completed' || state.status === 'supplementing') return state;
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'yibiao-content-layout-'));
  const targetIds = new Set(result.sections.map(section => section.section_id));
  // 每次复查重新导出当前 HTML，但同一轮使用相同模板，避免检测口径变化。
  const inspect = async () => {
    signal.throwIfAborted();
    const rechecking = state.status === 'rechecking';
    onActivity?.({ progress: { step: 'layout-export', label: rechecking ? '正在重新导出自检文档' : '正在组装自检文档' } });
    const output = await exporter.build(snapshot, { layoutCheck: true, onProgress: event =>
      onActivity?.({ progress: { step: 'layout-export', label: `${rechecking ? '复查：' : ''}${event.message}` } }) });
    signal.throwIfAborted();
    const file = path.join(directory, '格式自检.docx');
    fs.writeFileSync(file, output.buffer);
    onActivity?.({ progress: { step: 'layout-inspect', label: rechecking ? '正在复查页栏留白' : '正在检测页栏留白' } });
    const layout = await layoutDocument(file, signal);
    signal.throwIfAborted();
    const page = snapshot.export_format.page;
    return analyzeLayout(layout, output.layoutSources, targetIds, page?.orientation === 'landscape' && page.two_column);
  };
  try {
    snapshot ||= exporter.prepare();
    if (state.status === 'checking') {
      const gaps = await inspect();
      const jobs = result.sections.flatMap(section => {
        const items = gaps.filter(gap => gap.section_id === section.section_id);
        return items.length ? [{ section_id: section.section_id, file: section.file, original_words: section.words, gaps: items }] : [];
      });
      layout.save({ ...state, jobs, status: jobs.length ? 'supplementing' : 'completed', remaining_gaps: [] });
    }
    if (state.status === 'rechecking') layout.save({ ...state, status: 'completed', remaining_gaps: await inspect() });
    return layout.get();
  } finally {
    // directory 由本函数在系统临时目录创建，包含的只有本轮自检 Word；删不掉不影响自检结果。
    await removeTemporaryDir(directory);
  }
}

module.exports = { readWordLayout, readWordPageAnchors, analyzeLayout, runContentLayoutCheck };
