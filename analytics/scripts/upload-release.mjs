import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

// 把 electron-builder 产物上传到 R2 的 release/ 前缀，并生成客户端自定义检查用的 latest.json。
// electron-updater 读 latest.yml / latest-mac.yml；客户端 UI 读 latest.json 展示版本和更新说明。
const SCRIPT_DIR = path.dirname(fileURLToPath(import.meta.url));
const WORKER_DIR = path.resolve(SCRIPT_DIR, '../worker');
const DEFAULT_DIR = path.resolve(SCRIPT_DIR, '../../client/release');
const DEFAULT_BASE_URL = 'https://analytics.editor.vip/release';

const DISTRIBUTABLE_PATTERN = /\.(exe|msi|dmg|zip|yml|blockmap)$/i;
// wrangler r2 object put 单文件硬上限 300 MiB，超过需改用 S3 API 分片上传。
const MAX_OBJECT_MIB = 300;
const CONTENT_TYPES = {
  yml: 'text/yaml; charset=utf-8',
  json: 'application/json; charset=utf-8',
  exe: 'application/octet-stream',
  msi: 'application/octet-stream',
  dmg: 'application/octet-stream',
  zip: 'application/zip',
  blockmap: 'application/octet-stream',
};

function readArg(name, fallback = '') {
  const index = process.argv.indexOf(name);
  if (index >= 0 && process.argv[index + 1]) return process.argv[index + 1];
  const inline = process.argv.find((item) => item.startsWith(`${name}=`));
  return inline ? inline.slice(name.length + 1) : fallback;
}

function contentTypeFor(name) {
  const ext = String(name.split('.').pop() || '').toLowerCase();
  return CONTENT_TYPES[ext] || 'application/octet-stream';
}

function readVersion(dir) {
  const ymlPath = path.join(dir, 'latest.yml');
  if (!fs.existsSync(ymlPath)) return '';
  const text = fs.readFileSync(ymlPath, 'utf-8');
  return (/^version:\s*(.+)$/m.exec(text)?.[1] || '').trim();
}

function uploadFile(bucket, dir, name) {
  const fullPath = path.join(dir, name);
  const key = `${bucket}/release/${name}`;
  const result = spawnSync(
    'npx',
    ['wrangler', 'r2', 'object', 'put', key, `--file=${fullPath}`, `--content-type=${contentTypeFor(name)}`, '--remote'],
    { cwd: WORKER_DIR, encoding: 'utf-8', maxBuffer: 32 * 1024 * 1024 },
  );
  if (result.status !== 0) {
    throw new Error(`上传失败 ${name}\n${result.stderr || result.stdout || ''}`);
  }
}

function uploadManifest(bucket, tempFile) {
  const result = spawnSync(
    'npx',
    ['wrangler', 'r2', 'object', 'put', `${bucket}/release/latest.json`, `--file=${tempFile}`, '--content-type=application/json; charset=utf-8', '--remote'],
    { cwd: WORKER_DIR, encoding: 'utf-8', maxBuffer: 32 * 1024 * 1024 },
  );
  if (result.status !== 0) {
    throw new Error(`上传失败 latest.json\n${result.stderr || result.stdout || ''}`);
  }
}

function main() {
  const dir = path.resolve(readArg('--dir', DEFAULT_DIR));
  const bucket = readArg('--bucket', 'openbidkit');
  const baseUrl = readArg('--base-url', DEFAULT_BASE_URL).replace(/\/+$/, '');
  const platform = readArg('--platform', 'all');
  const body = readArg('--notes', '');

  if (!fs.existsSync(dir)) {
    throw new Error(`产物目录不存在：${dir}`);
  }

  const version = readVersion(dir);
  if (!version) {
    throw new Error('未找到 latest.yml 或其中的 version 字段，请先执行打包。');
  }

  const allNames = fs.readdirSync(dir).filter((name) => DISTRIBUTABLE_PATTERN.test(name));
  const names = allNames.filter((name) => {
    if (platform === 'all') return true;
    const isMac = /-mac-(x64|arm64)/i.test(name) || name === 'latest-mac.yml';
    const isWin = /-win-x64/i.test(name) || name === 'latest.yml';
    return platform === 'win' ? isWin : isMac;
  });

  if (!names.length) {
    throw new Error(`目录里没有可上传的分发文件：${dir}`);
  }

  console.log(`[release] 版本 ${version}，上传 ${names.length} 个文件到 ${bucket}/release/`);
  const uploaded = [];
  for (const name of names) {
    const bytes = fs.statSync(path.join(dir, name)).size;
    const sizeMb = (bytes / 1024 / 1024).toFixed(1);
    if (bytes > MAX_OBJECT_MIB * 1024 * 1024) {
      console.warn(`[release] 跳过 ${name}（${sizeMb} MB 超过 wrangler 单文件 ${MAX_OBJECT_MIB} MiB 上限，请用 GitHub Release 分发）`);
      continue;
    }
    console.log(`[release] ↑ ${name} (${sizeMb} MB)`);
    uploadFile(bucket, dir, name);
    uploaded.push(name);
  }

  const files = uploaded
    .filter((name) => /\.(exe|msi|dmg|zip)$/i.test(name))
    .map((name) => ({
      name,
      url: `${baseUrl}/${encodeURIComponent(name)}`,
      size: fs.statSync(path.join(dir, name)).size,
      contentType: contentTypeFor(name),
    }));

  const manifest = {
    version,
    tagName: `v${version}`,
    name: `标书工作台 ${version}`,
    body,
    generatedAt: new Date().toISOString(),
    files,
  };
  console.log('[release] 生成 latest.json');
  const tempFile = path.join(WORKER_DIR, '.latest.json.tmp');
  fs.writeFileSync(tempFile, `${JSON.stringify(manifest, null, 2)}\n`, 'utf-8');
  try {
    uploadManifest(bucket, tempFile);
  } finally {
    fs.rmSync(tempFile, { force: true });
  }

  console.log(`[release] 完成：${baseUrl}/latest.json`);
}

try {
  main();
} catch (error) {
  console.error(`[release] ${error?.message || String(error)}`);
  process.exit(1);
}
