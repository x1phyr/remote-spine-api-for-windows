package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type Config struct {
	SpineAppPath      string `json:"spineAppPath"`
	ExportSettingPath string `json:"exportSettingPath"`
	Port              int    `json:"port"`
	TempDir           string `json:"tempDir"`
}

var config Config

func main() {
	// 加载配置文件
	exePath, _ := os.Executable()
	configPath := filepath.Join(filepath.Dir(exePath), "config.json")
	// 优先使用当前工作目录下的 config.json
	if _, err := os.Stat("config.json"); err == nil {
		configPath = "config.json"
	}

	configData, err := os.ReadFile(configPath)
	if err != nil {
		log.Fatalf("读取配置文件失败 (%s): %v", configPath, err)
	}
	if err := json.Unmarshal(configData, &config); err != nil {
		log.Fatalf("解析配置文件失败: %v", err)
	}

	if config.SpineAppPath == "" {
		log.Fatal("config.json 中缺少 spineAppPath")
	}
	if config.ExportSettingPath == "" {
		log.Fatal("config.json 中缺少 exportSettingPath")
	}
	if config.Port == 0 {
		config.Port = 22222
	}
	if config.TempDir == "" {
		config.TempDir = filepath.Join(os.TempDir(), "spine-server")
	}

	// 确保临时目录存在
	if err := os.MkdirAll(config.TempDir, 0755); err != nil {
		log.Fatalf("创建临时目录失败: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/spine-json-2-skel", handleSpine)
	mux.HandleFunc("/", handleIndex)

	addr := fmt.Sprintf(":%d", config.Port)
	log.Printf("Spine API 服务已启动: http://localhost:%d/", config.Port)
	log.Printf("网页界面: http://localhost:%d/", config.Port)
	log.Printf("Spine 路径: %s", config.SpineAppPath)
	log.Printf("导出配置: %s", config.ExportSettingPath)
	log.Printf("临时目录: %s", config.TempDir)
	log.Println()
	log.Println("使用方式: POST /spine-json-2-skel 上传 Spine JSON，返回 .skel 二进制文件")
	log.Printf("命令格式: spine -i <input.json> -o <outputDir> -e <setting.export.json>")
	log.Printf("示例: curl -X POST http://localhost:%d/spine-json-2-skel -H \"Content-Type: application/json\" -d @your-spine.json -o output.skel", config.Port)

	if err := http.ListenAndServe(addr, mux); err != nil {
		log.Fatalf("服务启动失败: %v", err)
	}
}

func handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write([]byte(indexHTML))
}

func sendJSON(w http.ResponseWriter, statusCode int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(statusCode)
	json.NewEncoder(w).Encode(data)
}

func handleSpine(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		sendJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "仅支持 POST /spine-json-2-skel"})
		return
	}

	// 限制请求体 100MB
	r.Body = http.MaxBytesReader(w, r.Body, 100*1024*1024)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		sendJSON(w, http.StatusBadRequest, map[string]string{"error": "读取请求体失败: " + err.Error()})
		return
	}
	if len(body) == 0 {
		sendJSON(w, http.StatusBadRequest, map[string]string{"error": "请求体为空"})
		return
	}

	// 验证是合法 JSON，并提取 skeleton.name
	var parsed map[string]any
	if err := json.Unmarshal(body, &parsed); err != nil {
		sendJSON(w, http.StatusBadRequest, map[string]string{"error": "请求体不是合法的 JSON"})
		return
	}

	inputFileName := "spine"
	if skeleton, ok := parsed["skeleton"].(map[string]any); ok {
		if name, ok := skeleton["name"].(string); ok && name != "" {
			inputFileName = name
		}
	}

	// 创建临时目录
	taskId := fmt.Sprintf("%d_%s", time.Now().UnixMilli(), randomStr(6))
	taskDir := filepath.Join(config.TempDir, taskId)
	if err := os.MkdirAll(taskDir, 0755); err != nil {
		sendJSON(w, http.StatusInternalServerError, map[string]string{"error": "创建临时目录失败"})
		return
	}
	defer os.RemoveAll(taskDir)

	// 写入输入 JSON 文件
	inputJsonPath := filepath.Join(taskDir, inputFileName+".json")
	if err := os.WriteFile(inputJsonPath, body, 0644); err != nil {
		sendJSON(w, http.StatusInternalServerError, map[string]string{"error": "写入临时文件失败"})
		return
	}

	// 输出目录
	outputDir := filepath.Join(taskDir, "output")
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		sendJSON(w, http.StatusInternalServerError, map[string]string{"error": "创建输出目录失败"})
		return
	}

	log.Printf("[%s] 收到 Spine JSON (%d bytes), inputName=%s", taskId, len(body), inputFileName)

	// 调用 Spine: spine -i <input.json> -o <outputDir> -e <setting.export.json>
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, config.SpineAppPath,
		"-i", inputJsonPath,
		"-o", outputDir,
		"-e", config.ExportSettingPath,
	)
	log.Printf("执行: %s %s", config.SpineAppPath, strings.Join(cmd.Args[1:], " "))

	output, err := cmd.CombinedOutput()
	if err != nil {
		log.Printf("[%s] Spine 执行失败: %v\n%s", taskId, err, string(output))
		sendJSON(w, http.StatusInternalServerError, map[string]any{
			"success": false,
			"error":   "Spine 执行失败: " + err.Error(),
			"output":  string(output),
		})
		return
	}
	log.Printf("[%s] Spine 执行完成", taskId)
	if len(output) > 0 {
		log.Printf("output: %s", string(output))
	}

	// 查找输出的 .skel 文件
	skelPath, skelFileName := findSkelFile(outputDir, inputFileName)
	if skelPath == "" {
		files, _ := os.ReadDir(outputDir)
		fileNames := make([]string, 0, len(files))
		for _, f := range files {
			fileNames = append(fileNames, f.Name())
		}
		sendJSON(w, http.StatusInternalServerError, map[string]any{
			"success":        false,
			"error":          ".skel 文件未生成",
			"outputDirFiles": fileNames,
			"output":         string(output),
		})
		return
	}

	// 返回 .skel 二进制文件
	skelData, err := os.ReadFile(skelPath)
	if err != nil {
		sendJSON(w, http.StatusInternalServerError, map[string]string{"error": "读取 .skel 文件失败"})
		return
	}

	log.Printf("[%s] 返回 %s (%d bytes)", taskId, skelFileName, len(skelData))

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, skelFileName))
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(skelData)))
	w.Write(skelData)
}

func findSkelFile(outputDir, inputFileName string) (string, string) {
	// 优先查找同名 .skel
	expectedPath := filepath.Join(outputDir, inputFileName+".skel")
	if _, err := os.Stat(expectedPath); err == nil {
		return expectedPath, inputFileName + ".skel"
	}
	// 查找任意 .skel 文件
	entries, err := os.ReadDir(outputDir)
	if err != nil {
		return "", ""
	}
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".skel") {
			return filepath.Join(outputDir, entry.Name()), entry.Name()
		}
	}
	return "", ""
}

func randomStr(n int) string {
	const letters = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, n)
	for i := range b {
		b[i] = letters[rand.Intn(len(letters))]
	}
	return string(b)
}

const indexHTML = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<title>Spine JSON → Skel 转换器</title>
<style>
  * { margin: 0; padding: 0; box-sizing: border-box; }
  body { font-family: -apple-system, "Segoe UI", Roboto, sans-serif; background: #f0f2f5; color: #333; min-height: 100vh; display: flex; align-items: center; justify-content: center; }
  .container { background: #fff; border-radius: 12px; box-shadow: 0 2px 12px rgba(0,0,0,0.08); padding: 40px; width: 520px; max-width: 95vw; }
  h1 { font-size: 22px; font-weight: 600; margin-bottom: 6px; color: #1a1a2e; }
  .subtitle { font-size: 13px; color: #888; margin-bottom: 28px; }
  .drop-zone { border: 2px dashed #d0d0d0; border-radius: 8px; padding: 36px 20px; text-align: center; cursor: pointer; transition: all 0.2s; background: #fafafa; }
  .drop-zone:hover, .drop-zone.dragover { border-color: #4a90d9; background: #f0f7ff; }
  .drop-zone p { font-size: 14px; color: #666; }
  .drop-zone .icon { font-size: 36px; margin-bottom: 8px; }
  .file-list { margin-top: 16px; max-height: 180px; overflow-y: auto; }
  .file-item { display: flex; align-items: center; justify-content: space-between; padding: 8px 12px; background: #f8f9fa; border-radius: 6px; margin-bottom: 6px; font-size: 13px; }
  .file-item .name { flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .file-item .size { color: #999; margin-left: 12px; white-space: nowrap; }
  .file-item .remove { color: #e74c3c; cursor: pointer; margin-left: 8px; font-weight: bold; }
  .btn { display: block; width: 100%; padding: 12px; border: none; border-radius: 8px; font-size: 15px; font-weight: 600; cursor: pointer; transition: all 0.2s; margin-top: 20px; }
  .btn-primary { background: #4a90d9; color: #fff; }
  .btn-primary:hover:not(:disabled) { background: #3a7bc8; }
  .btn-primary:disabled { background: #b0c4de; cursor: not-allowed; }
  .progress-wrap { margin-top: 20px; display: none; }
  .progress-wrap.active { display: block; }
  .progress-bar { height: 6px; background: #e9ecef; border-radius: 3px; overflow: hidden; }
  .progress-bar .fill { height: 100%; background: #4a90d9; border-radius: 3px; transition: width 0.3s; width: 0%; }
  .progress-text { font-size: 12px; color: #888; margin-top: 6px; text-align: center; }
  .result { margin-top: 16px; padding: 12px; border-radius: 6px; font-size: 13px; display: none; }
  .result.success { display: block; background: #eafaf1; color: #27ae60; }
  .result.error { display: block; background: #fdf0ed; color: #e74c3c; }
</style>
</head>
<body>
<div class="container">
  <h1>Spine JSON → Skel</h1>
  <p class="subtitle">上传 Spine JSON 文件，转换为 .skel 二进制文件</p>

  <div class="drop-zone" id="dropZone">
    <div class="icon">📁</div>
    <p>拖拽文件到此处，或点击选择</p>
    <p style="font-size:12px;color:#aaa;margin-top:4px">支持多个 .json 文件</p>
  </div>
  <input type="file" id="fileInput" multiple accept=".json" style="display:none">

  <div class="file-list" id="fileList"></div>

  <button class="btn btn-primary" id="convertBtn" disabled>开始转换</button>

  <div class="progress-wrap" id="progressWrap">
    <div class="progress-bar"><div class="fill" id="progressFill"></div></div>
    <div class="progress-text" id="progressText">准备中...</div>
  </div>

  <div class="result" id="resultBox"></div>
</div>

<script>
const dropZone = document.getElementById('dropZone');
const fileInput = document.getElementById('fileInput');
const fileList = document.getElementById('fileList');
const convertBtn = document.getElementById('convertBtn');
const progressWrap = document.getElementById('progressWrap');
const progressFill = document.getElementById('progressFill');
const progressText = document.getElementById('progressText');
const resultBox = document.getElementById('resultBox');

let selectedFiles = [];

dropZone.addEventListener('click', () => fileInput.click());
dropZone.addEventListener('dragover', e => { e.preventDefault(); dropZone.classList.add('dragover'); });
dropZone.addEventListener('dragleave', () => dropZone.classList.remove('dragover'));
dropZone.addEventListener('drop', e => {
  e.preventDefault();
  dropZone.classList.remove('dragover');
  addFiles(e.dataTransfer.files);
});
fileInput.addEventListener('change', () => { addFiles(fileInput.files); fileInput.value = ''; });

function addFiles(files) {
  for (const f of files) {
    if (!f.name.endsWith('.json')) continue;
    if (selectedFiles.some(s => s.name === f.name)) continue;
    selectedFiles.push(f);
  }
  renderFileList();
}

function renderFileList() {
  fileList.innerHTML = '';
  selectedFiles.forEach((f, i) => {
    const div = document.createElement('div');
    div.className = 'file-item';
    const sizeKB = (f.size / 1024).toFixed(1);
    div.innerHTML = '<span class="name">' + escapeHtml(f.name) + '</span><span class="size">' + sizeKB + ' KB</span><span class="remove" data-idx="' + i + '">✕</span>';
    fileList.appendChild(div);
  });
  convertBtn.disabled = selectedFiles.length === 0;
}

function escapeHtml(s) { const d = document.createElement('div'); d.textContent = s; return d.innerHTML; }

fileList.addEventListener('click', e => {
  if (e.target.classList.contains('remove')) {
    selectedFiles.splice(parseInt(e.target.dataset.idx), 1);
    renderFileList();
  }
});

convertBtn.addEventListener('click', startConvert);

async function startConvert() {
  if (selectedFiles.length === 0) return;
  convertBtn.disabled = true;
  resultBox.className = 'result';
  resultBox.style.display = 'none';
  progressWrap.classList.add('active');

  const total = selectedFiles.length;
  let done = 0, success = 0, fail = 0;

  for (const file of selectedFiles) {
    progressText.textContent = '转换中 (' + (done + 1) + '/' + total + '): ' + file.name;
    progressFill.style.width = ((done / total) * 100) + '%';

    try {
      const body = await file.arrayBuffer();
      const resp = await fetch('/spine-json-2-skel', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: body,
      });

      if (!resp.ok) {
        const text = await resp.text();
        console.error(file.name, text);
        fail++;
      } else {
        const blob = await resp.blob();
        const skelName = file.name.replace(/\.json$/i, '.skel');
        downloadBlob(blob, skelName);
        success++;
      }
    } catch (err) {
      console.error(file.name, err);
      fail++;
    }
    done++;
    progressFill.style.width = ((done / total) * 100) + '%';
  }

  progressText.textContent = '完成';
  progressFill.style.width = '100%';

  resultBox.style.display = 'block';
  if (fail === 0) {
    resultBox.className = 'result success';
    resultBox.textContent = '全部转换成功！共 ' + success + ' 个文件';
  } else {
    resultBox.className = 'result error';
    resultBox.textContent = '完成: ' + success + ' 成功, ' + fail + ' 失败';
  }

  selectedFiles = [];
  renderFileList();
  convertBtn.disabled = false;
}

function downloadBlob(blob, filename) {
  const a = document.createElement('a');
  a.href = URL.createObjectURL(blob);
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  setTimeout(() => { URL.revokeObjectURL(a.href); a.remove(); }, 100);
}
</script>
</body>
</html>`

