import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { once } from 'node:events';
import { createServer } from 'node:http';
import readline from 'node:readline';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';

const sidecar = fileURLToPath(new URL('../src/index.mjs', import.meta.url));
const good = '<p style="margin:0;font-size:24px">工艺流程和验收节点</p>';
const crowded = `<style>
  p { position: absolute; top: 80px; left: 80px; margin: 0; font-size: 24px; }
  .small { top: 120px; font-size: 12px; }
  .outside { top: 950px; }
  .clip { top: 160px; width: 30px; overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
  .fixed { position: fixed; top: 215px; transform: scale(.75); }
  .covered { top: 260px; }
  .cover { position: absolute; top: 257px; left: 79px; width: 140px; height: 40px; background-color: white; }
</style>
<p class="first">施工准备</p><p class="second">质量检验</p>
<p class="small">字号过小</p>
<p class="outside">越界内容</p><p class="clip">文字应该完整显示</p>
<p class="fixed">固定定位文字</p><p class="covered">被前景遮挡</p><div class="cover"></div>`;

test('HTML sidecar renders each fixed frame and reports repair issues from Chromium', { timeout: 30_000 }, async (t) => {
  const child = spawn(process.execPath, [sidecar], {
    env: { ...process.env, RENDER_HOST: '127.0.0.1', RENDER_PORT: '0', AGENT_INTERNAL_TOKEN: '' },
    stdio: ['ignore', 'pipe', 'inherit'],
  });
  const stopped = once(child, 'exit');
  t.after(async () => {
    child.kill();
    await stopped;
  });

  const address = await new Promise((resolve, reject) => {
    const lines = readline.createInterface({ input: child.stdout });
    const ready = line => {
      const match = line.match(/已启动 (http:\/\/127\.0\.0\.1:\d+)/);
      if (!match) return;
      lines.off('line', ready);
      resolve(match[1]);
    };
    lines.on('line', ready);
    child.once('error', reject);
    child.once('exit', code => reject(new Error(`render sidecar exited with ${code}`)));
  });

  const request = async body => {
    const response = await fetch(address + '/render/html', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
      signal: AbortSignal.timeout(8_000),
    });
    return { status: response.status, ...(await response.json()) };
  };

  const verifyPNG = (data, width, height, scale) => {
    assert.equal(data.width, width);
    assert.equal(data.height, height);
    const png = Buffer.from(data.png, 'base64');
    assert.deepEqual(png.subarray(0, 8), Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]));
    assert.equal(png.readUInt32BE(16), width * scale);
    assert.equal(png.readUInt32BE(20), height * scale);
  };

  for (const [frameSize, height] of Object.entries({ square: 1240, wide: 827, tall: 1653, panorama: 698 })) {
    const response = await request({ html: good, frameSize, checkLayout: true });
    assert.equal(response.status, 200);
    assert.deepEqual(response.data.layoutIssues, []);
    verifyPNG(response.data, 1240, height, 2);
  }

  const repair = await request({ html: crowded, checkLayout: true });
  assert.equal(repair.status, 200);
  assert.equal(repair.data.width, 1240);
  assert.equal(repair.data.height, 827);
  assert.equal(repair.data.png, undefined);
  for (const issue of ['字号过小', '超出截图画布', '容器裁切', '省略截断', '内容发生重叠', '固定或粘性定位', '缩放变形', '前景元素遮挡']) {
    assert.ok(repair.data.layoutIssues.some(message => message.includes(issue)), repair.data.layoutIssues.join('\n'));
  }
  assert.ok(repair.data.layoutIssues.length <= 12);

  const unchecked = await request({ html: crowded, frameSize: 'wide', checkLayout: false });
  assert.deepEqual(unchecked.data.layoutIssues, []);
  verifyPNG(unchecked.data, 1240, 827, 2);

  const empty = await request({ html: '<p><!-- invisible --></p>', frameSize: 'wide', checkLayout: true });
  assert.ok(empty.data.layoutIssues.includes('截图画布没有可见内容'));

  let fetchedResources = 0;
  const external = createServer((_, response) => {
    fetchedResources++;
    response.end();
  });
  external.listen(0, '127.0.0.1');
  await once(external, 'listening');
  t.after(() => external.close());
  const blockedContent = await request({
    html: `<html><head><link rel="stylesheet" href="http://127.0.0.1:${external.address().port}/diagram.css"></head>
      <body><span></span><script>document.querySelector("span").textContent="脚本生成内容"</script></body></html>`,
    frameSize: 'wide', checkLayout: true,
  });
  assert.ok(blockedContent.data.layoutIssues.includes('截图画布没有可见内容'));
  assert.equal(fetchedResources, 0);

  const legacy = await request({ html: good, width: 333, height: 170, scale: 1 });
  assert.equal(legacy.data.layoutIssues, undefined);
  verifyPNG(legacy.data, 333, 170, 1);
  const invalid = await request({ html: good, frameSize: 'letter' });
  assert.equal(invalid.status, 400);
  assert.equal(invalid.error.code, 'INVALID_ARGUMENT');
});
