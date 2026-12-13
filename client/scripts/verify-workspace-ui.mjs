import assert from 'node:assert/strict';
import { createRequire } from 'node:module';
import { mkdir } from 'node:fs/promises';

// Requires Playwright and its Chromium browser. All authenticated API responses are isolated fixtures.
const { chromium } = createRequire(import.meta.url)('playwright');
const baseURL = process.env.MILOBID_TEST_URL || 'http://127.0.0.1:18452';
const output = process.env.MILOBID_TEST_OUTPUT;
if (output) await mkdir(output, { recursive: true });
const browser = await chromium.launch({ headless: true });
const user = { id: 'ui-test-user', tenantId: 'ui-test-workspace', role: 'member' };
const checkPaths = /\/api\/(duplicate-check|rejection-check|blind-check)\//;
const labels = ['标书查重', '废标项检查', '暗标合规检查'];
const context = await browser.newContext({ viewport: { width: 1440, height: 960 } });
let project = null;
const requests = [];
const errors = [];
await context.addInitScript(({ user }) => {
  localStorage.setItem('yb_user', JSON.stringify(user));
  localStorage.setItem('yb_access_token', 'isolated-ui-test');
}, { user });
await context.route('**/api/**', async route => {
  const path = new URL(route.request().url()).pathname;
  requests.push({ path, projectId: route.request().headers()['x-project-id'] });
  let data = {};
  if (path === '/api/public/bootstrap') data = { demoAuthBypass: false };
  else if (path === '/api/auth/me') data = user;
  else if (path === '/api/projects/current') data = project;
  else if (path === '/api/projects/list') data = { items: project ? [project] : [] };
  else if (path.endsWith('/get-pending-question')) data = null;
  else if (path === '/api/config/runtime') data = { concurrency_limit: 1, image_model: {}, components: { file_parser: {} } };
  else if (path === '/api/documents/list') data = { items: [] };
  else if (path.endsWith('/list-presets') || path.endsWith('/get-credential-words')) data = [];
  else if (path.endsWith('/load-state')) data = { step: path.includes('rejection-check') ? 'documents' : 'upload', presetTab: 'system', resultTab: 'summary' };
  if (path === '/api/events') return route.fulfill({ contentType: 'text/event-stream', body: ': test\n\n' });
  await route.fulfill({ contentType: 'application/json', body: JSON.stringify({ ok: true, data }) });
});
const page = await context.newPage();
page.on('pageerror', error => errors.push(error.stack));
try {
  await page.goto(baseURL);
  await page.getByRole('heading', { name: '新建你的第一个工程项目' }).waitFor();
  for (let index = 0; index < labels.length; index++) {
    const before = requests.filter(item => checkPaths.test(item.path)).length;
    await page.getByRole('button', { name: labels[index], exact: true }).click();
    await page.getByText('请先创建或选择工程项目', { exact: true }).waitFor();
    await page.waitForTimeout(300);
    const emptyBounds = await page.locator('.project-check-empty').boundingBox();
    const contentBounds = await page.getByRole('region', { name: '主内容' }).boundingBox();
    assert.ok(emptyBounds.width > contentBounds.width * 0.8, 'Empty state should fill the content area');
    assert.equal(requests.filter(item => checkPaths.test(item.path)).length, before, `${labels[index]} sent a project request in an empty workspace`);
    assert.equal(await page.getByText('缺少项目标识', { exact: false }).count(), 0);
    if (output) await page.screenshot({ path: `${output}/empty-check-${index + 1}.png` });
    await page.getByRole('button', { name: '前往工程项目', exact: true }).click();
    await page.getByRole('button', { name: '新建工程项目', exact: true }).waitFor();
  }
  await page.getByRole('button', { name: '说明', exact: true }).click();
  await page.getByRole('heading', { name: '从项目底料到标书交付' }).waitFor();
  assert.equal(await page.getByRole('link', { name: '开源许可声明' }).count(), 0);
  assert.equal(await page.getByRole('button', { name: '下载此版本源码' }).count(), 0);
  await page.getByRole('button', { name: '知道了', exact: true }).click();
  const sourceRequestsBefore = requests.filter(item => item.path.includes('/root/source')).length;
  await page.goto(`${baseURL}/?window=license`);
  await page.getByRole('heading', { name: '新建你的第一个工程项目' }).waitFor();
  assert.equal(await page.getByRole('heading', { name: '开源许可', exact: true }).count(), 0);
  assert.equal(requests.filter(item => item.path.includes('/root/source')).length, sourceRequestsBefore);

  // A project appearing while a check empty state is visible must mount the real page.
  await page.getByRole('button', { name: labels[0], exact: true }).click();
  project = { id: 'ui-test-project', name: '隔离界面测试工程' };
  await page.evaluate(({ user, project }) => {
    localStorage.setItem(`yb_current_project:${user.tenantId}:${user.id}`, project.id);
    window.dispatchEvent(new Event('milobid:project-changed'));
  }, { user, project });
  for (let index = 0; index < labels.length; index++) {
    if (index) await page.getByRole('button', { name: labels[index], exact: true }).click();
    const prefix = ['/api/duplicate-check/', '/api/rejection-check/', '/api/blind-check/'][index];
    await page.waitForFunction(() => !document.body.textContent.includes('请先创建或选择工程项目'));
    await page.waitForTimeout(700);
    const calls = requests.filter(item => item.path === `${prefix}load-state`);
    assert.ok(calls.length, `${labels[index]} did not load the existing project`);
    assert.ok(calls.every(item => item.projectId === project.id), `${labels[index]} lost project scope`);
  }
  const beforeClear = requests.filter(item => checkPaths.test(item.path)).length;
  project = null;
  await page.evaluate(({ user }) => {
    localStorage.removeItem(`yb_current_project:${user.tenantId}:${user.id}`);
    window.dispatchEvent(new Event('milobid:project-changed'));
  }, { user });
  await page.getByText('请先创建或选择工程项目', { exact: true }).waitFor();
  await page.waitForTimeout(300);
  assert.equal(requests.filter(item => checkPaths.test(item.path)).length, beforeClear);
  assert.deepEqual(errors, [], 'Browser runtime errors');

  const admin = await browser.newContext();
  await admin.addInitScript(({ user }) => {
    localStorage.setItem('yb_user', JSON.stringify({ ...user, role: 'admin' }));
    localStorage.setItem('yb_access_token', 'isolated-ui-test');
  }, { user });
  await admin.route('**/api/**', route => {
    const path = new URL(route.request().url()).pathname;
    const data = path === '/api/auth/me' ? { ...user, role: 'admin' }
      : path.endsWith('/source-status') ? { available: true, fileName: 'test-source.tar.gz' } : {};
    return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ ok: true, data }) });
  });
  const adminPage = await admin.newPage();
  await adminPage.goto(`${baseURL}/?window=license`);
  await adminPage.getByRole('heading', { name: '开源许可', exact: true }).waitFor();
  await adminPage.getByRole('button', { name: '下载此版本源码', exact: true }).waitFor();
  await admin.close();

  const signedOut = await browser.newContext();
  const login = await signedOut.newPage();
  await login.goto(baseURL);
  await login.getByRole('heading', { name: '登录 MiloBid' }).waitFor();
  assert.equal(await login.locator('form input').count(), 2);
  assert.equal(await login.getByText('工作区标识', { exact: false }).count(), 0);
  if (output) await login.screenshot({ path: `${output}/login.png` });
  await signedOut.close();
  console.log('PASS empty workspace checks, navigation, member guide and direct license access, project scope restoration, administrator source entry, login without workspace ID');
} finally {
  if (errors.length) console.error(errors);
  if (errors.length) console.error(requests);
  await browser.close();
}
