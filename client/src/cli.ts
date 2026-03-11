#!/usr/bin/env node

import * as path from 'node:path';
import * as fs from 'node:fs';
import { convertFile, convertFiles, convertDir, type ConvertOptions, type ConvertResult } from './index.js';

// ====== 使用说明 ======
const USAGE = `
spine-client - 远程 Spine JSON → .skel 转换工具

用法:
  spine-client [选项] <模式> <参数...>

模式:
  file   <input.json> [output.skel]        转换单个文件
  files  <file1.json> <file2.json> ...      转换多个文件
  dir    <inputDir> [outputDir]             批量转换文件夹

选项:
  -s, --server <url>         服务器地址 (默认: http://10.126.126.66:22222)
  -c, --concurrency <n>      并发数 (默认: 4)
  -o, --output-dir <dir>     输出目录 (用于 files 模式)
  -t, --timeout <ms>         请求超时(ms) (默认: 120000)
  -h, --help                 显示帮助

示例:
  spine-client file hero.json hero.skel
  spine-client files a.json b.json c.json -o ./output
  spine-client dir ./spine_jsons ./spine_skels
  spine-client -s http://192.168.1.100:22222 dir ./input ./output
`.trim();

// ====== 参数解析 ======
interface CliArgs {
  mode: 'file' | 'files' | 'dir' | 'help';
  positional: string[];
  server: string;
  concurrency: number;
  outputDir?: string;
  timeout: number;
}

function parseArgs(argv: string[]): CliArgs {
  const args: CliArgs = {
    mode: 'help',
    positional: [],
    server: 'http://10.126.126.66:22222',
    concurrency: 4,
    timeout: 120_000,
  };

  let i = 0;
  while (i < argv.length) {
    const arg = argv[i];
    switch (arg) {
      case '-h':
      case '--help':
        args.mode = 'help';
        return args;
      case '-s':
      case '--server':
        args.server = argv[++i];
        break;
      case '-c':
      case '--concurrency':
        args.concurrency = parseInt(argv[++i], 10) || 4;
        break;
      case '-o':
      case '--output-dir':
        args.outputDir = argv[++i];
        break;
      case '-t':
      case '--timeout':
        args.timeout = parseInt(argv[++i], 10) || 120_000;
        break;
      default:
        if (!['file', 'files', 'dir'].includes(arg) && args.mode === 'help' && args.positional.length === 0) {
          // 第一个非选项参数作为模式
          args.positional.push(arg);
        } else {
          args.positional.push(arg);
        }
        break;
    }
    i++;
  }

  // 第一个 positional 是模式
  if (args.positional.length > 0) {
    const mode = args.positional[0];
    if (mode === 'file' || mode === 'files' || mode === 'dir') {
      args.mode = mode;
      args.positional = args.positional.slice(1);
    }
  }

  return args;
}

// ====== 结果打印 ======
function printResults(results: ConvertResult[]) {
  let successCount = 0;
  let failCount = 0;

  for (const r of results) {
    if (r.success) {
      successCount++;
      console.log(`  ✓ ${r.inputPath} → ${r.outputPath} (${r.bytes} bytes)`);
    } else {
      failCount++;
      console.error(`  ✗ ${r.inputPath} — ${r.error}`);
    }
  }

  console.log();
  console.log(`完成: ${successCount} 成功, ${failCount} 失败, 共 ${results.length} 个`);
}

// ====== 默认 .skel 输出路径 ======
function defaultSkelPath(jsonPath: string, outputDir?: string): string {
  const basename = path.basename(jsonPath, '.json') + '.skel';
  if (outputDir) {
    return path.join(outputDir, basename);
  }
  return path.join(path.dirname(jsonPath), basename);
}

// ====== 主流程 ======
async function main() {
  const args = parseArgs(process.argv.slice(2));

  if (args.mode === 'help' || args.positional.length === 0) {
    console.log(USAGE);
    process.exit(0);
  }

  const options: ConvertOptions = {
    serverUrl: args.server,
    timeout: args.timeout,
  };

  console.log(`服务器: ${options.serverUrl}`);
  console.log();

  switch (args.mode) {
    case 'file': {
      const inputPath = path.resolve(args.positional[0]);
      const outputPath = args.positional[1]
        ? path.resolve(args.positional[1])
        : defaultSkelPath(inputPath, args.outputDir);

      if (!fs.existsSync(inputPath)) {
        console.error(`文件不存在: ${inputPath}`);
        process.exit(1);
      }

      console.log(`转换: ${inputPath}`);
      const result = await convertFile(inputPath, outputPath, options);
      printResults([result]);
      process.exit(result.success ? 0 : 1);
      break;
    }

    case 'files': {
      const files = args.positional.map((p) => {
        const inputPath = path.resolve(p);
        return {
          input: inputPath,
          output: defaultSkelPath(inputPath, args.outputDir),
        };
      });

      // 检查文件存在
      for (const f of files) {
        if (!fs.existsSync(f.input)) {
          console.error(`文件不存在: ${f.input}`);
          process.exit(1);
        }
      }

      console.log(`转换 ${files.length} 个文件 (并发: ${args.concurrency})`);
      const results = await convertFiles(files, options, args.concurrency);
      printResults(results);
      process.exit(results.every((r) => r.success) ? 0 : 1);
      break;
    }

    case 'dir': {
      const inputDir = path.resolve(args.positional[0]);
      const outputDir = args.positional[1] ? path.resolve(args.positional[1]) : inputDir;

      if (!fs.existsSync(inputDir)) {
        console.error(`目录不存在: ${inputDir}`);
        process.exit(1);
      }

      console.log(`扫描目录: ${inputDir}`);
      console.log(`输出目录: ${outputDir}`);
      console.log(`并发数: ${args.concurrency}`);
      console.log();

      const results = await convertDir(inputDir, outputDir, options, args.concurrency);
      printResults(results);
      process.exit(results.every((r) => r.success) ? 0 : 1);
      break;
    }
  }
}

main().catch((err) => {
  console.error('未捕获错误:', err);
  process.exit(1);
});
