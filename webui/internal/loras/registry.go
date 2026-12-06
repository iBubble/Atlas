package loras

import (
	"encoding/json"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"srvor-webui/internal/keys"
)

// SupportedTargets 列出支持 LoRA 挂载的模型网关与代理目标。
var SupportedTargets = []string{
	keys.TargetT2I,
	keys.TargetI2I,
	keys.TargetImage,
	keys.TargetVideo,
}

// LoraSpec 描述单个可用 LoRA 适配器或官方 Turbo 加速权重的完整元数据。
type LoraSpec struct {
	ID               string   `json:"id"`
	Target           string   `json:"target"`
	Name             string   `json:"name"`
	Effect           string   `json:"effect"`
	Description      string   `json:"description"`
	Kind             string   `json:"kind"`
	HostPath         string   `json:"host_path"`
	LocalPath        string   `json:"local_path"`
	RecommendedScale float64  `json:"recommended_scale"`
	MinScale         float64  `json:"min_scale"`
	MaxScale         float64  `json:"max_scale"`
	TriggerWords     []string `json:"trigger_words"`
	RecommendedSteps int      `json:"recommended_steps"`
	Tasks            []string `json:"tasks"`
	SourceURL        string   `json:"source_url"`
	SizeMB           float64  `json:"size_mb"`
	Verified         bool     `json:"verified"`
	VerifyNote       string   `json:"verify_note"`
	Enabled          bool     `json:"enabled"`
}

type catalogFile struct {
	Version   int        `json:"version"`
	UpdatedAt string     `json:"updated_at"`
	Loras     []LoraSpec `json:"loras"`
}

// Registry 动态读取 catalog.json 与内置 Turbo 权重并校验本地文件有效性。
type Registry struct {
	lorasDir       string
	turboFL2VPath  string
	turboRef2VPath string
}

// NewRegistry 创建 LoRA 注册中心实例；每次查询都会动态扫描磁盘配置。
func NewRegistry(lorasDir, turboFL2VPath, turboRef2VPath string) *Registry {
	cleanDir := strings.TrimSpace(lorasDir)
	if cleanDir != "" {
		cleanDir = filepath.Clean(cleanDir)
	}
	return &Registry{
		lorasDir:       cleanDir,
		turboFL2VPath:  strings.TrimSpace(turboFL2VPath),
		turboRef2VPath: strings.TrimSpace(turboRef2VPath),
	}
}

// EffectiveLocalPath 返回容器内加载使用的有效权重路径（优先 local_path，为空则回退 host_path）。
func EffectiveLocalPath(spec LoraSpec) string {
	if lp := strings.TrimSpace(spec.LocalPath); lp != "" {
		return lp
	}
	return strings.TrimSpace(spec.HostPath)
}

// List 返回指定底座当前已启用且通过本地校验的 LoRA 列表与目录更新时间。
func (r *Registry) List(target string) ([]LoraSpec, string) {
	byTarget, updatedAt := r.ListAll()
	norm := strings.ToLower(strings.TrimSpace(target))
	if norm == "" {
		out := make([]LoraSpec, 0)
		for _, t := range SupportedTargets {
			out = append(out, byTarget[t]...)
		}
		return out, updatedAt
	}
	if list, ok := byTarget[norm]; ok {
		return list, updatedAt
	}
	return []LoraSpec{}, updatedAt
}

// ListAll 返回按底座（t2i/i2i/image/video）分组的已校验 LoRA 映射及更新时间。
func (r *Registry) ListAll() (map[string][]LoraSpec, string) {
	if r == nil {
		return emptyTargetMap(), ""
	}
	return r.loadSnapshot()
}

// Resolve 根据目标底座与 LoRA ID 或名称查找已启用且校验通过的 LoRA（优先精确匹配 ID）。
func (r *Registry) Resolve(target, idOrName string) (LoraSpec, bool) {
	if r == nil {
		return LoraSpec{}, false
	}
	query := strings.TrimSpace(idOrName)
	if query == "" {
		return LoraSpec{}, false
	}
	list, _ := r.List(target)
	for _, spec := range list {
		if spec.ID == query {
			return spec, true
		}
	}
	for _, spec := range list {
		if strings.EqualFold(spec.ID, query) {
			return spec, true
		}
	}
	for _, spec := range list {
		if spec.Name == query || strings.EqualFold(spec.Name, query) {
			return spec, true
		}
	}
	return LoraSpec{}, false
}

// HandleList 处理 GET /api/loras（支持 ?target=t2i|i2i|image|video），禁止缓存。
func (r *Registry) HandleList(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodGet {
		writeListJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "仅支持 GET 方法"})
		return
	}
	target := strings.ToLower(strings.TrimSpace(req.URL.Query().Get("target")))
	if target != "" && !isSupportedTarget(target) {
		writeListJSON(w, http.StatusBadRequest, map[string]any{"error": "不支持的 target 参数，仅支持 t2i / i2i / image / video"})
		return
	}

	byTarget, updatedAt := r.ListAll()
	loras := make([]LoraSpec, 0)
	if target != "" {
		loras = byTarget[target]
	} else {
		for _, t := range SupportedTargets {
			loras = append(loras, byTarget[t]...)
		}
	}
	writeListJSON(w, http.StatusOK, map[string]any{
		"updated_at": updatedAt,
		"loras":      loras,
		"by_target":  byTarget,
	})
}

func (r *Registry) loadSnapshot() (map[string][]LoraSpec, string) {
	byTarget := emptyTargetMap()
	var updatedAt string
	var latestMod time.Time

	if r.lorasDir != "" {
		catPath := filepath.Join(r.lorasDir, "catalog.json")
		if info, err := os.Stat(catPath); err == nil && info.Mode().IsRegular() {
			latestMod = info.ModTime()
			if raw, err := os.ReadFile(catPath); err == nil && len(raw) > 0 {
				var cat catalogFile
				if json.Unmarshal(raw, &cat) == nil {
					updatedAt = strings.TrimSpace(cat.UpdatedAt)
					for _, rawSpec := range cat.Loras {
						spec := normalizeSpec(rawSpec)
						if isValidSpecFiles(spec) && !hasLoraID(byTarget[spec.Target], spec.ID) {
							byTarget[spec.Target] = append(byTarget[spec.Target], spec)
						}
					}
				}
			}
		}
	}

	r.appendBuiltinTurbos(byTarget, &latestMod)
	if updatedAt == "" && !latestMod.IsZero() {
		updatedAt = latestMod.Format(time.RFC3339)
	}
	return byTarget, updatedAt
}

func (r *Registry) appendBuiltinTurbos(byTarget map[string][]LoraSpec, latestMod *time.Time) {
	if r.turboFL2VPath != "" {
		if info, ok := isNonEmptyRegularFile(r.turboFL2VPath); ok {
			if info.ModTime().After(*latestMod) {
				*latestMod = info.ModTime()
			}
			if !hasLoraID(byTarget[keys.TargetVideo], "turbo4") {
				byTarget[keys.TargetVideo] = append(byTarget[keys.TargetVideo], LoraSpec{
					ID: "turbo4", Target: keys.TargetVideo,
					Name: "FL2V Turbo 4步加速（官方）", Effect: "首尾帧 4 步极速生成（steps=5, shift=6）",
					Description: "MiniMax-H3 官方 FL2V 首尾帧 4 步加速 LoRA，固定推荐推理 5 步、flow_shift=6。",
					Kind:        "turbo", HostPath: r.turboFL2VPath, LocalPath: r.turboFL2VPath,
					RecommendedScale: 1.0, MinScale: 1.0, MaxScale: 1.0,
					TriggerWords: []string{}, RecommendedSteps: 5, Tasks: []string{"fl2va"},
					SizeMB: roundSizeMB(info.Size()), Verified: true, VerifyNote: "MiniMax-H3 官方内置权重", Enabled: true,
				})
			}
		}
	}
	if r.turboRef2VPath != "" {
		if info, ok := isNonEmptyRegularFile(r.turboRef2VPath); ok {
			if info.ModTime().After(*latestMod) {
				*latestMod = info.ModTime()
			}
			if !hasLoraID(byTarget[keys.TargetVideo], "turbo8") {
				byTarget[keys.TargetVideo] = append(byTarget[keys.TargetVideo], LoraSpec{
					ID: "turbo8", Target: keys.TargetVideo,
					Name: "Ref2V Turbo 8步加速（官方）", Effect: "主体参考 8 步极速生成（steps=9, shift=6）",
					Description: "MiniMax-H3 官方 Ref2V 主体参考 8 步加速 LoRA，固定推荐推理 9 步、flow_shift=6。",
					Kind:        "turbo", HostPath: r.turboRef2VPath, LocalPath: r.turboRef2VPath,
					RecommendedScale: 1.0, MinScale: 1.0, MaxScale: 1.0,
					TriggerWords: []string{}, RecommendedSteps: 9, Tasks: []string{"ref2va"},
					SizeMB: roundSizeMB(info.Size()), Verified: true, VerifyNote: "MiniMax-H3 官方内置权重", Enabled: true,
				})
			}
		}
	}
}

func normalizeSpec(spec LoraSpec) LoraSpec {
	spec.ID = strings.TrimSpace(spec.ID)
	spec.Target = strings.ToLower(strings.TrimSpace(spec.Target))
	spec.Name = strings.TrimSpace(spec.Name)
	spec.Effect = strings.TrimSpace(spec.Effect)
	spec.Description = strings.TrimSpace(spec.Description)
	spec.Kind = strings.ToLower(strings.TrimSpace(spec.Kind))
	spec.HostPath = strings.TrimSpace(spec.HostPath)
	spec.LocalPath = strings.TrimSpace(spec.LocalPath)
	if spec.TriggerWords == nil {
		spec.TriggerWords = []string{}
	}
	if spec.Tasks == nil {
		spec.Tasks = []string{}
	}
	return spec
}

func isValidSpecFiles(spec LoraSpec) bool {
	if !spec.Enabled || spec.ID == "" || !isSupportedTarget(spec.Target) || spec.HostPath == "" {
		return false
	}
	if spec.Kind == "peft" {
		info, err := os.Stat(spec.HostPath)
		if err != nil || !info.IsDir() {
			return false
		}
		_, okCfg := isNonEmptyRegularFile(filepath.Join(spec.HostPath, "adapter_config.json"))
		_, okWeight := isNonEmptyRegularFile(filepath.Join(spec.HostPath, "adapter_model.safetensors"))
		return okCfg && okWeight
	}
	_, ok := isNonEmptyRegularFile(spec.HostPath)
	return ok
}

func emptyTargetMap() map[string][]LoraSpec {
	m := make(map[string][]LoraSpec, len(SupportedTargets))
	for _, t := range SupportedTargets {
		m[t] = []LoraSpec{}
	}
	return m
}

func isSupportedTarget(target string) bool {
	for _, t := range SupportedTargets {
		if t == target {
			return true
		}
	}
	return false
}

func isNonEmptyRegularFile(p string) (os.FileInfo, bool) {
	info, err := os.Stat(p)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
		return nil, false
	}
	return info, true
}

func hasLoraID(list []LoraSpec, id string) bool {
	for _, item := range list {
		if item.ID == id {
			return true
		}
	}
	return false
}

func roundSizeMB(bytes int64) float64 {
	return math.Round(float64(bytes)/(1024*1024)*10) / 10
}

func writeListJSON(w http.ResponseWriter, code int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(payload)
}
