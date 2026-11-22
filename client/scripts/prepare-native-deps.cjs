const { execFileSync } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

// 跨平台打包补齐 canvas 平台二进制。
// @napi-rs/canvas 的二进制放在各平台独立的 optionalDependency 包里，npm 只装当前系统那一份；
// 直接打其他平台的包会带进错误架构的 .node（Windows 上表现为启动即报 DOMMatrix is not defined）。
// 这里按目标平台把对应二进制补进 node_modules，不改 package.json，npm ci 之后重跑即可恢复。
const CLIENT_ROOT = path.resolve(__dirname, '..');
const PACKAGE_SCOPE = '@napi-rs';
const PACKAGE_BASE = 'canvas';
const MAX_SCAN_DEPTH = 8;

const PLATFORM_SUFFIX = {
  'win32-x64': 'win32-x64-msvc',
  'win32-arm64': 'win32-arm64-msvc',
  'darwin-x64': 'darwin-x64',
  'darwin-arm64': 'darwin-arm64',
  'linux-x64': 'linux-x64-gnu',
  'linux-arm64': 'linux-arm64-gnu',
};

function readArg(name, fallback = '') {
  const prefix = `${name}=`;
  const index = process.argv.indexOf(name);
  if (index >= 0 && process.argv[index + 1]) return process.argv[index + 1];
  const inline = process.argv.find((item) => item.startsWith(prefix));
  return inline ? inline.slice(prefix.length) : fallback;
}

/** 展开目标平台；all 表示该平台的全部架构。 */
function resolveTargets(platform, arch) {
  if (arch !== 'all') return [`${platform}-${arch}`];
  return Object.keys(PLATFORM_SUFFIX).filter((key) => key.startsWith(`${platform}-`));
}

/** 递归找出所有 @napi-rs/canvas 实例：npm 会把不同版本放到嵌套 node_modules，每份都要单独补齐。 */
function collectCanvasDirs(dir, depth = 0, results = []) {
  if (depth > MAX_SCAN_DEPTH) return results;
  const nodeModules = path.join(dir, 'node_modules');
  let entries;
  try {
    entries = fs.readdirSync(nodeModules);
  } catch {
    return results;
  }

  const canvasDir = path.join(nodeModules, PACKAGE_SCOPE, PACKAGE_BASE);
  if (fs.existsSync(path.join(canvasDir, 'package.json'))) results.push(canvasDir);

  for (const entry of entries) {
    if (entry === '.bin' || entry === '.cache') continue;
    if (entry.startsWith('@')) {
      const scopeDir = path.join(nodeModules, entry);
      let subs;
      try {
        subs = fs.readdirSync(scopeDir);
      } catch {
        continue;
      }
      for (const sub of subs) collectCanvasDirs(path.join(scopeDir, sub), depth + 1, results);
      continue;
    }
    collectCanvasDirs(path.join(nodeModules, entry), depth + 1, results);
  }
  return results;
}

/** 下载指定版本并整体替换目标目录；先落临时目录，失败不会留下半份文件。 */
function downloadTo(pkgName, version, targetDir) {
  const tempDir = fs.mkdtempSync(path.join(os.tmpdir(), 'yb-native-'));
  try {
    const packed = execFileSync('npm', ['pack', `${pkgName}@${version}`, '--silent', '--pack-destination', tempDir], {
      encoding: 'utf8',
      windowsHide: true,
    }).trim();
    const fileName = packed.split(/\r?\n/).filter(Boolean).pop();
    const archive = path.join(tempDir, fileName || '');
    if (!fileName || !fs.existsSync(archive)) {
      throw new Error(`npm pack 未产出安装包：${pkgName}@${version}`);
    }

    const extractDir = path.join(tempDir, 'extract');
    fs.mkdirSync(extractDir, { recursive: true });
    execFileSync('tar', ['-xzf', archive, '-C', extractDir], { windowsHide: true });

    fs.rmSync(targetDir, { recursive: true, force: true });
    fs.mkdirSync(targetDir, { recursive: true });
    fs.cpSync(path.join(extractDir, 'package'), targetDir, { recursive: true });
  } finally {
    fs.rmSync(tempDir, { recursive: true, force: true });
  }
}

/** 确保该 canvas 实例旁边存在目标平台二进制，版本取实例自己声明的 optionalDependency。 */
function ensurePlatformBinary(canvasDir, suffix) {
  const canvasPkg = JSON.parse(fs.readFileSync(path.join(canvasDir, 'package.json'), 'utf8'));
  const pkgName = `${PACKAGE_SCOPE}/canvas-${suffix}`;
  const version = canvasPkg.optionalDependencies?.[pkgName] || canvasPkg.version;
  // 平台包与 canvas 同属 @napi-rs 作用域，放同级即可被 require 解析到。
  const targetDir = path.join(path.dirname(canvasDir), `${PACKAGE_BASE}-${suffix}`);
  const installedJson = path.join(targetDir, 'package.json');

  if (fs.existsSync(installedJson)) {
    const installed = JSON.parse(fs.readFileSync(installedJson, 'utf8'));
    if (installed.version === version) {
      console.log(`[native-deps] 已就绪 ${pkgName}@${version}`);
      return;
    }
  }

  console.log(`[native-deps] 下载 ${pkgName}@${version} → ${path.relative(CLIENT_ROOT, targetDir)}`);
  downloadTo(pkgName, version, targetDir);
}

function main() {
  const platform = readArg('--platform', process.platform);
  const arch = readArg('--arch', process.arch);
  const targets = resolveTargets(platform, arch);
  if (!targets.length) {
    throw new Error(`不支持的目标平台：${platform}-${arch}`);
  }

  const canvasDirs = collectCanvasDirs(CLIENT_ROOT);
  if (!canvasDirs.length) {
    console.log('[native-deps] 未安装 @napi-rs/canvas，跳过');
    return;
  }

  console.log(`[native-deps] canvas 实例 ${canvasDirs.length} 个，目标平台：${targets.join(', ')}`);
  for (const target of targets) {
    const suffix = PLATFORM_SUFFIX[target];
    if (!suffix) {
      console.warn(`[native-deps] 未配置平台后缀，跳过 ${target}`);
      continue;
    }
    for (const canvasDir of canvasDirs) ensurePlatformBinary(canvasDir, suffix);
  }
  console.log('[native-deps] 完成');
}

try {
  main();
} catch (error) {
  console.error(error?.stack || error?.message || String(error));
  process.exit(1);
}
