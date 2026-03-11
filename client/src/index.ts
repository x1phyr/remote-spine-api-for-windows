import * as http from 'node:http';
import * as fs from 'node:fs';
import * as path from 'node:path';

export interface ConvertOptions {
  /** 服务器地址，如 http://10.126.126.66:22222 */
  serverUrl: string;
  /** 请求超时时间(ms)，默认 120000 */
  timeout?: number;
}

export interface ConvertResult {
  inputPath: string;
  outputPath: string;
  success: boolean;
  error?: string;
  bytes?: number;
}

/**
 * 将单个 spine json 文件通过远程服务转换为 .skel 文件
 */
export async function convertFile(
  inputJsonPath: string,
  outputSkelPath: string,
  options: ConvertOptions,
): Promise<ConvertResult> {
  const result: ConvertResult = {
    inputPath: inputJsonPath,
    outputPath: outputSkelPath,
    success: false,
  };

  try {
    // 读取 JSON 文件
    const jsonData = fs.readFileSync(inputJsonPath);

    // 确保输出目录存在
    const outputDir = path.dirname(outputSkelPath);
    fs.mkdirSync(outputDir, { recursive: true });

    // 发送请求
    const skelData = await postToServer(jsonData, options);

    // 检查返回是否是错误 JSON
    if (skelData.length < 1024) {
      const text = skelData.toString('utf-8');
      if (text.startsWith('{') && text.includes('"error"')) {
        const errObj = JSON.parse(text);
        result.error = errObj.error || text;
        return result;
      }
    }

    // 写入 .skel 文件
    fs.writeFileSync(outputSkelPath, skelData);
    result.success = true;
    result.bytes = skelData.length;
  } catch (err: any) {
    result.error = err.message || String(err);
  }

  return result;
}

/**
 * 批量转换多个文件
 * @param files 输入输出路径对
 * @param options 连接选项
 * @param concurrency 并发数，默认 4
 */
export async function convertFiles(
  files: Array<{ input: string; output: string }>,
  options: ConvertOptions,
  concurrency = 4,
): Promise<ConvertResult[]> {
  const results: ConvertResult[] = [];
  const queue = [...files];

  async function worker() {
    while (queue.length > 0) {
      const item = queue.shift()!;
      const result = await convertFile(item.input, item.output, options);
      results.push(result);
    }
  }

  const workers = Array.from({ length: Math.min(concurrency, files.length) }, () => worker());
  await Promise.all(workers);

  return results;
}

/**
 * 批量转换文件夹下所有 .json 文件
 * @param inputDir 输入文件夹（递归扫描）
 * @param outputDir 输出文件夹（保持目录结构）
 * @param options 连接选项
 * @param concurrency 并发数
 */
export async function convertDir(
  inputDir: string,
  outputDir: string,
  options: ConvertOptions,
  concurrency = 4,
): Promise<ConvertResult[]> {
  const jsonFiles = findJsonFiles(inputDir);
  if (jsonFiles.length === 0) {
    console.log(`目录下未找到 .json 文件: ${inputDir}`);
    return [];
  }

  const files = jsonFiles.map((jsonPath) => {
    const relativePath = path.relative(inputDir, jsonPath);
    const skelName = relativePath.replace(/\.json$/i, '.skel');
    return {
      input: jsonPath,
      output: path.join(outputDir, skelName),
    };
  });

  return convertFiles(files, options, concurrency);
}

// ====== 内部工具函数 ======

function findJsonFiles(dir: string): string[] {
  const results: string[] = [];
  const entries = fs.readdirSync(dir, { withFileTypes: true });
  for (const entry of entries) {
    const fullPath = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      results.push(...findJsonFiles(fullPath));
    } else if (entry.isFile() && entry.name.endsWith('.json')) {
      results.push(fullPath);
    }
  }
  return results;
}

function postToServer(body: Buffer, options: ConvertOptions): Promise<Buffer> {
  return new Promise((resolve, reject) => {
    const url = new URL('/spine-json-2-skel', options.serverUrl);
    const isHttps = url.protocol === 'https:';
    if (isHttps) {
      reject(new Error('暂不支持 HTTPS'));
      return;
    }

    const req = http.request(
      {
        hostname: url.hostname,
        port: url.port || 80,
        path: url.pathname,
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          'Content-Length': body.length,
        },
        timeout: options.timeout ?? 120_000,
      },
      (res) => {
        const chunks: Buffer[] = [];
        res.on('data', (chunk: Buffer) => chunks.push(chunk));
        res.on('end', () => {
          const data = Buffer.concat(chunks);
          if (res.statusCode !== 200) {
            const text = data.toString('utf-8');
            reject(new Error(`服务器返回 ${res.statusCode}: ${text}`));
            return;
          }
          resolve(data);
        });
        res.on('error', reject);
      },
    );

    req.on('error', reject);
    req.on('timeout', () => {
      req.destroy();
      reject(new Error('请求超时'));
    });

    req.write(body);
    req.end();
  });
}
