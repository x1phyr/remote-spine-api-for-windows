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

	addr := fmt.Sprintf(":%d", config.Port)
	log.Printf("Spine API 服务已启动: http://localhost:%d/", config.Port)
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
