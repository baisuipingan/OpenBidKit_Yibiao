import { openDocumentForExport } from '@docx-editor.dev/core/export';
import { resolveDefaultSurfaceMeasurer } from '@docx-editor.dev/core/layout';
import { analyzeLayout } from './contentLayoutAnalysis.cjs';

globalThis.inspectWordLayout = async ({ docx, sources, twoColumn }) => {
  await document.fonts.ready;
  const canvas = document.createElement('canvas');
  const { measurer, producer } = resolveDefaultSurfaceMeasurer(96 / 72, { context: canvas.getContext('2d') });
  if (producer !== 'canvas-measurer') throw new Error('Word 格式自检未取得 Canvas 字体测量器');
  const opened = openDocumentForExport(Uint8Array.from(atob(docx), character => character.charCodeAt(0)), { measurer, producer });
  if (!opened.ok) throw new Error('Word 格式自检解析失败');
  try {
    const layout = await opened.session.layout();
    return analyzeLayout(layout, sources, new Set(sources.map(source => source.section_id)), twoColumn);
  } finally {
    opened.session.dispose();
  }
};
