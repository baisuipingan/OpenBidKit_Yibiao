import { resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { build } from 'esbuild';

if (!process.argv[2]) throw new Error('请提供自检测量 bundle 的输出路径');
await build({
  entryPoints: [fileURLToPath(new URL('../electron/shared/webWordLayout.mjs', import.meta.url))],
  outfile: resolve(process.argv[2]),
  bundle: true,
  platform: 'browser',
  format: 'esm',
  minify: true,
  // These imports are confined to the editor's optional Node file access path.
  external: ['fs', 'fs/promises', 'url', 'path'],
});
