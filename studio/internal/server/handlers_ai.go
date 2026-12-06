package server

import (
	"net/http"
	"strings"

	"srvor-studio/internal/storage"
	"srvor-studio/internal/tasks"
)

type imageGenParams struct {
	Engine  string   `json:"engine"`
	Prompt  string   `json:"prompt"`
	Size    string   `json:"size"`
	Steps   int      `json:"steps"`
	Seed    int64    `json:"seed"`
	RefURLs []string `json:"ref_urls"`
}

type videoGenParams struct {
	Prompt        string  `json:"prompt"`
	Duration      float64 `json:"duration"`
	FPS           int     `json:"fps"`
	TurboMode     string  `json:"turbo_mode"`
	Steps         int     `json:"steps"`
	FlowShift     float64 `json:"flow_shift"`
	Seed          int64   `json:"seed"`
	AspectRatio   string  `json:"aspect_ratio"`
	AntiLiquify   bool    `json:"anti_liquify"`
	FirstFrameURL string  `json:"first_frame_url"`
	LastFrameURL  string  `json:"last_frame_url"`
}

func (s *Server) handleGenerateImage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	nodeID := r.PathValue("nodeId")
	proj, err := s.store.GetProject(id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	node, ok := findNode(proj.Designs, nodeID)
	if !ok {
		writeError(w, http.StatusNotFound, "设计节点不存在")
		return
	}

	var req imageGenParams
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "生图参数 JSON 无效: "+err.Error())
		return
	}
	t := s.submitImageTask(proj, node, req)
	writeJSON(w, http.StatusAccepted, map[string]any{"task_id": t.ID, "task": t})
}

func (s *Server) handleGenerateImagesBatch(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	proj, err := s.store.GetProject(id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	var req struct {
		NodeIDs     []string `json:"node_ids"`
		OnlyMissing bool     `json:"only_missing"`
		Engine      string   `json:"engine"`
		Size        string   `json:"size"`
		Steps       int      `json:"steps"`
	}
	_ = decodeJSON(w, r, &req)

	want := make(map[string]bool, len(req.NodeIDs))
	for _, nid := range req.NodeIDs {
		want[nid] = true
	}

	var submitted []*tasks.Task
	var ids []string
	for _, node := range proj.Designs {
		if len(want) > 0 && !want[node.ID] {
			continue
		}
		if req.OnlyMissing && node.ActiveImageID != "" {
			continue
		}
		t := s.submitImageTask(proj, node, imageGenParams{
			Engine: req.Engine,
			Size:   req.Size,
			Steps:  req.Steps,
		})
		submitted = append(submitted, t)
		ids = append(ids, t.ID)
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"task_ids": ids,
		"tasks":    submitted,
		"count":    len(ids),
	})
}

func (s *Server) handleGenerateVideo(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	nodeID := r.PathValue("nodeId")
	proj, err := s.store.GetProject(id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	node, ok := findNode(proj.Designs, nodeID)
	if !ok {
		writeError(w, http.StatusNotFound, "设计节点不存在")
		return
	}

	var req videoGenParams
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "视频参数 JSON 无效: "+err.Error())
		return
	}
	t, err := s.submitVideoTask(proj, node, req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"task_id": t.ID, "task": t})
}

func (s *Server) handleGenerateVideosBatch(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	proj, err := s.store.GetProject(id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	var req struct {
		NodeIDs     []string `json:"node_ids"`
		OnlyMissing bool     `json:"only_missing"`
		Duration    float64  `json:"duration"`
		FPS         int      `json:"fps"`
		TurboMode   string   `json:"turbo_mode"`
		FlowShift   float64  `json:"flow_shift"`
		AntiLiquify bool     `json:"anti_liquify"`
	}
	_ = decodeJSON(w, r, &req)

	want := make(map[string]bool, len(req.NodeIDs))
	for _, nid := range req.NodeIDs {
		want[nid] = true
	}

	var submitted []*tasks.Task
	var ids []string
	for _, node := range proj.Designs {
		if len(want) > 0 && !want[node.ID] {
			continue
		}
		if req.OnlyMissing && node.ActiveVideoID != "" {
			continue
		}
		t, subErr := s.submitVideoTask(proj, node, videoGenParams{
			Duration:    req.Duration,
			FPS:         req.FPS,
			TurboMode:   req.TurboMode,
			FlowShift:   req.FlowShift,
			AntiLiquify: req.AntiLiquify,
		})
		if subErr != nil {
			continue
		}
		submitted = append(submitted, t)
		ids = append(ids, t.ID)
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"task_ids": ids,
		"tasks":    submitted,
		"count":    len(ids),
	})
}

func findNode(nodes []storage.DesignNode, id string) (storage.DesignNode, bool) {
	for _, n := range nodes {
		if n.ID == id {
			return n, true
		}
	}
	return storage.DesignNode{}, false
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
