import { existsSync } from 'node:fs';

// Release bundles include the shared source beside the sidecar entry point.
// Development reads it directly from the renderer's source tree.
const packaged = new URL('./chrome/index.mjs', import.meta.url);
const chromeSource = existsSync(packaged)
  ? packaged
  : new URL('../../../../client/electron/shared/chrome/index.mjs', import.meta.url);

export async function renderWordChrome(page, renderHTML) {
  const { buildChrome, cmToPx, normalizeHex, DEFAULT_BAR, DEFAULT_ACCENT } = await import(chromeSource);
  page = {
    ...page,
    chrome_bar_color: normalizeHex(page.chrome_bar_color, DEFAULT_BAR),
    chrome_accent_color: normalizeHex(page.chrome_accent_color, DEFAULT_ACCENT),
  };
  const { layout, textLayout, headerSvg, footerSvg } = buildChrome(page);

  async function rasterize(svg, heightCm) {
    if (!svg || !(heightCm > 0)) return undefined;
    const width = Math.max(1, Math.round(cmToPx(layout.widthCm)));
    const height = Math.max(1, Math.round(cmToPx(heightCm)));
    const inline = svg.replace('<svg ', `<svg style="display:block;width:${width}px;height:${height}px" `);
    const html = `<!doctype html><html><body style="margin:0;overflow:hidden">${inline}</body></html>`;
    const result = await renderHTML(html, { width, height, scale: 3, staticDocument: true });
    return result.png;
  }

  return {
    assets: {
      header_height_cm: layout.headerHeightCm,
      footer_height_cm: layout.footerHeightCm,
      footer_top_cm: layout.footerTopCm,
      footer_distance_cm: layout.footerDistanceCm,
      header_distance_cm: layout.headerDistanceCm,
      margin_top_cm: layout.marginTopCm,
      margin_bottom_cm: layout.marginBottomCm,
      text_layout: textLayout,
    },
    headerPNG: await rasterize(headerSvg, layout.headerHeightCm),
    footerPNG: await rasterize(footerSvg, layout.footerHeightCm),
  };
}
