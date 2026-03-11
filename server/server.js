const http = require('node:http');
const fs = require('node:fs');
const path = require('node:path');
const { execFile } = require('node:child_process');
const os = require('node:os');

// ====== 加载配置文件 ======
const CONFIG_PATH = path.join(__dirname, 'config.json');
if (!fs.existsSync(CONFIG_PATH)) {
  console.error(`配置文件不存在: ${CONFIG_PATH}`);
  process.exit(1);
}
const config = JSON.parse(fs.readFileSync(CONFIG_PATH, 'utf-8'));

const PORT = config.port || 22222;
const SPINE_APP_PATH = config.spineAppPath;
const EXPORT_SETTING_PATH = config.exportSettingPath;
const TEMP_DIR = config.tempDir || path.join(os.tmpdir(), 'spine-server');

// 校验必要配置
if (!SPINE_APP_PATH) {
  console.error('config.json 中缺少 spineAppPath');
  process.exit(1);
}
if (!EXPORT_SETTING_PATH) {
  console.error('config.json 中缺少 exportSettingPath');
  process.exit(1);
}

// 确保临时目录存在
fs.mkdirSync(TEMP_DIR, { recursive: true });

function sendJson(res, statusCode, data) {
  res.writeHead(statusCode, { 'Content-Type': 'application/json; charset=utf-8' });
  res.end(JSON.stringify(data));
}

function readBody(req) {
  return new Promise((resolve, reject) => {
    const chunks = [];
    let size = 0;
    const MAX_SIZE = 100 * 1024 * 1024; // 100MB 上限
    req.on('data', (chunk) => {
      size += chunk.length;
      if (size > MAX_SIZE) {
        reject(new Error('请求体超过 100MB 限制'));
        req.destroy();
        return;
      }
      chunks.push(chunk);
    });
    req.on('end', () => resolve(Buffer.concat(chunks)));
    req.on('error', reject);
  });
}

// ./spine -i input.json -o <outputDir> -e setting.export.json
// 输出文件: <outputDir>/<inputName>.skel
function runSpine(inputJsonPath, outputDir) {
  return new Promise((resolve, reject) => {
    const args = [
      '-i', inputJsonPath,
      '-o', outputDir,
      '-e', EXPORT_SETTING_PATH,
    ];
    console.log(`执行: ${SPINE_APP_PATH} ${args.join(' ')}`);
    execFile(SPINE_APP_PATH, args, { timeout: 120_000 }, (error, stdout, stderr) => {
      if (error) {
        reject({ error: error.message, stdout, stderr });
      } else {
        resolve({ stdout, stderr });
      }
    });
  });
}

const server = http.createServer(async (req, res) => {
  // 只接受 POST /spine
  if (req.method !== 'POST' || req.url !== '/spine') {
    return sendJson(res, 404, { error: '仅支持 POST /spine' });
  }

  let taskDir;
  try {
    const body = await readBody(req);
    if (!body.length) {
      return sendJson(res, 400, { error: '请求体为空' });
    }

    // 验证是合法 JSON
    try {
      JSON.parse(body);
    } catch {
      return sendJson(res, 400, { error: '请求体不是合法的 JSON' });
    }

    // 创建本次任务的临时目录
    const taskId = `${Date.now()}_${Math.random().toString(36).slice(2, 8)}`;
    taskDir = path.join(TEMP_DIR, taskId);
    fs.mkdirSync(taskDir, { recursive: true });

    // 解析请求体中的文件名（用于输入文件命名，Spine 会据此生成同名 .skel）
    const parsed = JSON.parse(body);
    const inputFileName = parsed.skeleton?.name || 'spine';

    // 写入输入 JSON 文件（保留原始文件名，Spine 根据此名生成 .skel）
    const inputJsonPath = path.join(taskDir, `${inputFileName}.json`);
    fs.writeFileSync(inputJsonPath, body);

    // -o 传入的是输出文件夹
    const outputDir = path.join(taskDir, 'output');
    fs.mkdirSync(outputDir, { recursive: true });

    console.log(`[${taskId}] 收到 Spine JSON (${body.length} bytes), inputName=${inputFileName}`);

    // 调用 Spine 导出: spine -i <input.json> -o <outputDir> -e <setting.export.json>
    const result = await runSpine(inputJsonPath, outputDir);
    console.log(`[${taskId}] Spine 执行完成`);
    if (result.stdout) console.log('stdout:', result.stdout);
    if (result.stderr) console.log('stderr:', result.stderr);

    // 输出文件: <outputDir>/<inputFileName>.skel
    const outputSkelPath = path.join(outputDir, `${inputFileName}.skel`);
    if (!fs.existsSync(outputSkelPath)) {
      // 尝试查找输出目录中任意 .skel 文件
      const allFiles = fs.readdirSync(outputDir);
      const skelFile = allFiles.find(f => f.endsWith('.skel'));
      if (!skelFile) {
        return sendJson(res, 500, {
          success: false,
          error: '.skel 文件未生成',
          outputDirFiles: allFiles,
          stdout: result.stdout,
          stderr: result.stderr,
        });
      }
      // 使用找到的 .skel 文件
      var actualSkelPath = path.join(outputDir, skelFile);
      var skelFileName = skelFile;
    } else {
      var actualSkelPath = outputSkelPath;
      var skelFileName = `${inputFileName}.skel`;
    }

    // 读取 .skel 二进制文件，直接返回给客户端下载
    const skelData = fs.readFileSync(actualSkelPath);
    console.log(`[${taskId}] 返回 ${skelFileName} (${skelData.length} bytes)`);

    res.writeHead(200, {
      'Content-Type': 'application/octet-stream',
      'Content-Disposition': `attachment; filename="${skelFileName}"`,
      'Content-Length': skelData.length,
    });
    res.end(skelData);
  } catch (err) {
    console.error('处理失败:', err);
    sendJson(res, 500, {
      success: false,
      error: typeof err === 'object' && err !== null ? (err.error || err.message) : String(err),
      detail: err.stderr || '',
    });
  } finally {
    // 清理临时文件
    if (taskDir && fs.existsSync(taskDir)) {
      fs.rmSync(taskDir, { recursive: true, force: true });
    }
  }
});

server.listen(PORT, () => {
  console.log(`Spine API 服务已启动: http://localhost:${PORT}/`);
  console.log(`Spine 路径: ${SPINE_APP_PATH}`);
  console.log(`导出配置: ${EXPORT_SETTING_PATH}`);
  console.log(`临时目录: ${TEMP_DIR}`);
  console.log(`\n使用方式: POST /spine 上传 Spine JSON，返回 .skel 二进制文件`);
  console.log(`命令格式: spine -i <input.json> -o <outputDir> -e <setting.export.json>`);
  console.log(`示例: curl -X POST http://localhost:${PORT}/spine -H "Content-Type: application/json" -d @your-spine.json -o output.skel`);
});
