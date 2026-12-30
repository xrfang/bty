import { createHash } from 'node:crypto';
import { mkdirSync, readFileSync, rmdirSync, rmSync, writeFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import tailwindcss from '@tailwindcss/vite';
import react from '@vitejs/plugin-react';
import { defineConfig, type Plugin } from 'vite';

function mpaRewrite(): Plugin {
  // dev 模式下把短路径深链重写到分组后的实际 html 位置（仅 dev server 生效）
  const pageMap: Record<string, string> = {
    '/': '/agent/index.html',
    '/login': '/agent/login/index.html',
    '/chat': '/agent/chat/index.html',
    '/settings': '/agent/settings/index.html',
    '/scheduled-tasks': '/agent/scheduled-tasks/index.html',
    '/gw': '/gateway/index.html',
    '/admin': '/gateway/admin/index.html',
    '/chatroom': '/gateway/chatroom/index.html',
  };
  return {
    name: 'mpa-rewrite',
    configureServer(server) {
      server.middlewares.use((req, _res, next) => {
        const url = req.url?.split('?')[0] || '';
        const target = pageMap[url];
        if (target) {
          req.url = target;
          if (req.originalUrl) {
            req.originalUrl = req.url;
          }
        }
        next();
      });
    },
  };
}

// 页面源文件按 agent/gateway 分组后位于 pages/{agent,gateway}/ 下，
const htmlOutputMap: Record<string, string> = {
  'agent/index.html': 'index.html',
  'agent/login/index.html': 'login/index.html',
  'agent/chat/index.html': 'chat/index.html',
  'agent/settings/index.html': 'settings/index.html',
  'agent/scheduled-tasks/index.html': 'scheduled-tasks/index.html',
  'gateway/index.html': 'gw/index.html',
  'gateway/admin/index.html': 'admin/index.html',
  'gateway/chatroom/index.html': 'gw/chatroom/index.html',
};

function htmlOutputFlatten(): Plugin {
  const outDir = resolve(__dirname, '../assets/frontend');
  return {
    name: 'html-output-flatten',
    apply: 'build',
    closeBundle() {
      for (const [from, to] of Object.entries(htmlOutputMap)) {
        const src = resolve(outDir, from);
        const dst = resolve(outDir, to);
        try {
          const content = readFileSync(src);
          mkdirSync(dirname(dst), { recursive: true });
          writeFileSync(dst, content);
          rmSync(src);
          // 清掉可能空了的父目录
          for (let d = dirname(src); d.startsWith(outDir) && d !== outDir; d = dirname(d)) {
            try {
              rmdirSync(d);
            } catch {
              break;
            }
          }
        } catch {
          // 源文件不存在时静默跳过
        }
      }
    },
  };
}

/**
 * KaTeX 的 katex.min.css 给每个字体 family 同时声明了三种格式：
 *   url(...woff2)format("woff2"),url(...woff)format("woff"),url(...ttf)format("truetype")
 * 现代浏览器只下第一个（woff2），但 Vite 默认会把全部 3 种格式的字体文件全部复制到
 * dist/assets/，导致 ~1.1 MB 的字体文件里约 2/3 从来不会被任何浏览器请求。
 *
 * 这个插件在打包最终阶段（generateBundle）：
 *   1. 从所有 css chunk 里把 woff/ttf 的 url() 引用删掉，
 *   2. 把对应的 KaTeX_* -*.woff 和 KaTeX_* -*.ttf 文件从 emit 列表里删掉。
 *
 * 结果：
 *   - 现代浏览器行为完全不变；
 *   - 老旧浏览器（IE / 旧 Safari 等）会回退到系统 serif 字体；
 *   - dist 体积砍掉约 750 KB。
 */
function katexWoff2Only(): Plugin {
  // 注意 Vite 处理后的 css 里 url(...) 和 format(...) 之间没有空格
  const dropWoff = /,url\([^)]+\.woff\)format\("woff"\)/g;
  const dropTtf = /,url\([^)]+\.ttf\)format\("truetype"\)/g;
  return {
    name: 'katex-woff2-only',
    apply: 'build',
    generateBundle(_options, bundle) {
      for (const fileName of Object.keys(bundle)) {
        const chunk = bundle[fileName];
        if (chunk.type !== 'asset') continue;
        // 1. 改 css
        if (fileName.endsWith('.css') && typeof chunk.source === 'string') {
          if (!/KaTeX_/.test(chunk.source)) continue;
          const before = chunk.source.length;
          chunk.source = chunk.source.replace(dropWoff, '').replace(dropTtf, '');
          this.debug?.(
            `[katex-woff2-only] stripped ${before - chunk.source.length} chars from ${fileName}`,
          );
        }
        // 2. 删 woff/ttf 文件
        if (/\.(woff|ttf)$/.test(fileName) && /KaTeX_/.test(fileName)) {
          delete bundle[fileName];
          this.debug?.(`[katex-woff2-only] dropped ${fileName}`);
        }
      }
    },
  };
}

/**
 * 抽取 css 里 data:font/...;base64,XXX 内联字体为同源 woff2/woff/ttf/otf 文件。
 *
 * 触发原因：KaTeX_Size3 这条字体的 woff2 被 KaTeX 作者以 data: URL 形式内联进
 * katex.min.css，font-src 'self' 不放 data: 会让浏览器拦截。
 * 不限 KaTeX：扫描所有 css chunk，未来任何库升级再 inline 字体都会被自动抽出。
 */
function extractInlineFonts(): Plugin {
  const RE = /data:font\/(woff2?|truetype|opentype);base64,([A-Za-z0-9+/=]+)/g;
  const extFor = (fmt: string) => (fmt === 'truetype' ? 'ttf' : fmt === 'opentype' ? 'otf' : fmt);
  const emitted = new Set<string>();
  return {
    name: 'extract-inline-fonts',
    apply: 'build',
    generateBundle(_options, bundle) {
      for (const fileName of Object.keys(bundle)) {
        const chunk = bundle[fileName];
        if (chunk.type !== 'asset') continue;
        if (!fileName.endsWith('.css') || typeof chunk.source !== 'string') continue;
        const src = chunk.source;
        const modified = src.replace(RE, (_match, fmt, b64) => {
          const buf = Buffer.from(b64, 'base64');
          const hash = createHash('sha256').update(buf).digest('hex').slice(0, 8);
          const ext = extFor(fmt);
          const assetName = `inline-font-${hash}.${ext}`;
          if (!emitted.has(assetName)) {
            emitted.add(assetName);
            this.emitFile({
              type: 'asset',
              fileName: `assets/${assetName}`,
              source: buf,
            });
            this.debug?.(
              `[extract-inline-fonts] emitted assets/${assetName} (${buf.length} bytes)`,
            );
          }
          return `/assets/${assetName}`;
        });
        if (modified !== src) {
          chunk.source = modified;
          this.debug?.(`[extract-inline-fonts] rewrote ${fileName}`);
        }
      }
    },
  };
}

export default defineConfig({
  root: resolve(__dirname, 'pages'),
  appType: 'mpa',
  publicDir: resolve(__dirname, 'public'),
  plugins: [
    mpaRewrite(),
    htmlOutputFlatten(),
    katexWoff2Only(),
    extractInlineFonts(),
    react(),
    tailwindcss(),
  ],
  resolve: {
    alias: {
      '@': resolve(__dirname, '.'),
    },
  },
  optimizeDeps: {
    include: [
      'react',
      'react-dom',
      'react-dom/client',
      'katex',
      'react-markdown',
      'remark-gfm',
      'remark-math',
      'rehype-katex',
      'react-syntax-highlighter',
    ],
  },
  server: {
    proxy: {
      // 后端 hap 的路由不依赖 Host header，所以保留客户端原始 host
      // （changeOrigin: false）以便后端 checkOrigin() 能通过。
      // 如果改为 changeOrigin: true，则需要后端同时支持 X-Forwarded-Host
      // （当前已支持），但 http-proxy 在 WS upgrade 路径上不会自动写
      // X-Forwarded-Host，且 vite 默认未开 xfwd，WS 仍会校验失败。
      '/api': {
        target: 'http://localhost:28900',
        changeOrigin: false,
      },
      '/ws': {
        target: 'ws://localhost:28900',
        ws: true,
        changeOrigin: false,
      },
    },
  },
  build: {
    outDir: resolve(__dirname, '../assets/frontend'),
    emptyOutDir: true,
    rollupOptions: {
      input: {
        '.': resolve(__dirname, 'pages/agent/index.html'),
        login: resolve(__dirname, 'pages/agent/login/index.html'),
        chat: resolve(__dirname, 'pages/agent/chat/index.html'),
        settings: resolve(__dirname, 'pages/agent/settings/index.html'),
        'scheduled-tasks': resolve(__dirname, 'pages/agent/scheduled-tasks/index.html'),
        gw: resolve(__dirname, 'pages/gateway/index.html'),
        admin: resolve(__dirname, 'pages/gateway/admin/index.html'),
        chatroom: resolve(__dirname, 'pages/gateway/chatroom/index.html'),
      },
      output: {
        // 把 markdown 渲染重依赖按库拆分，避免单一超大异步 chunk
        manualChunks(id: string) {
          if (id.includes('node_modules/katex')) return 'katex';
          if (id.includes('node_modules/react-syntax-highlighter')) return 'syntax-highlighter';
          if (
            id.includes('node_modules/react-markdown') ||
            id.includes('node_modules/remark-') ||
            id.includes('node_modules/rehype-') ||
            id.includes('node_modules/unified') ||
            id.includes('node_modules/mdast-') ||
            id.includes('node_modules/hast-') ||
            id.includes('node_modules/micromark')
          ) {
            return 'markdown-core';
          }
        },
      },
    },
  },
});
