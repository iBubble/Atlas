package storage

import "time"

// Project 表示学生设计作业 AI 视频工坊的单个项目完整数据。
type Project struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
	PDF       *PDFInfo        `json:"pdf,omitempty"`
	Analysis  *DesignAnalysis `json:"analysis,omitempty"`
	Designs   []DesignNode    `json:"designs"`
	Editor    EditorProject   `json:"editor"`
}

// PDFInfo 保存上传的作业 PDF 文件及其逐页渲染与文本提取结果。
type PDFInfo struct {
	Filename  string    `json:"filename"`
	PageCount int       `json:"page_count"`
	Pages     []PDFPage `json:"pages"`
}

// PDFPage 表示 PDF 单页的渲染图片、缩略图、尺寸及提取文本。
type PDFPage struct {
	PageNum  int    `json:"page_num"`
	ImageURL string `json:"image_url"`
	ThumbURL string `json:"thumb_url"`
	Text     string `json:"text"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
}

// DesignAnalysis 保存多模态大模型对整套设计作业的全局解析结果。
type DesignAnalysis struct {
	Title         string    `json:"title"`
	Author        string    `json:"author"`
	ClassInfo     string    `json:"class_info"`
	Theme         string    `json:"theme"`
	DesignConcept string    `json:"design_concept"`
	StyleBible    string    `json:"style_bible"`
	OverallPages  []int     `json:"overall_pages"`
	RawSummary    string    `json:"raw_summary"`
	AnalyzedAt    time.Time `json:"analyzed_at"`
}

// DesignNode 表示全案中的一个设计节点（1 个整体全景或若干局部节点）。
type DesignNode struct {
	ID             string       `json:"id"`
	Kind           string       `json:"kind"` // "overview" | "detail"
	Title          string       `json:"title"`
	Subtitle       string       `json:"subtitle"`
	Description    string       `json:"description"`
	PageNums       []int        `json:"page_nums"`
	Order          int          `json:"order"`
	RefImageURL    string       `json:"ref_image_url"`
	T2IPrompt      string       `json:"t2i_prompt"`
	I2IPrompt      string       `json:"i2i_prompt"`
	VideoPrompt    string       `json:"video_prompt"`
	DefaultCaption string       `json:"default_caption"`
	Images         []MediaAsset `json:"images"`
	ActiveImageID  string       `json:"active_image_id"`
	Videos         []MediaAsset `json:"videos"`
	ActiveVideoID  string       `json:"active_video_id"`
}

// MediaAsset 表示单个生成或上传的图像/视频资产版本记录。
type MediaAsset struct {
	ID        string    `json:"id"`
	URL       string    `json:"url"`
	Filename  string    `json:"filename"`
	Engine    string    `json:"engine"`
	Prompt    string    `json:"prompt"`
	Seed      int64     `json:"seed"`
	Size      string    `json:"size"`
	Duration  float64   `json:"duration"`
	FPS       int       `json:"fps"`
	TurboMode string    `json:"turbo_mode"`
	Steps     int       `json:"steps"`
	RefURLs   []string  `json:"ref_urls,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}
