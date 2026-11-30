package ai

import (
	"fmt"
	"strings"

	"srvor-studio/internal/storage"
)

const analyzeSystemPrompt = `你是一名资深建筑/景观/空间设计导师与 AI 视频导演。请仔细阅读学生提交的设计作业 PDF 图像及文字，提取结构化全案设计数据并编写可直接用于 AI 生图与图生视频的专业中文提示词。

要求严格输出单个合法 JSON 对象（不要输出任何额外说明或 Markdown 以外的文字），JSON Schema 如下：
{
  "title": "作品主标题",
  "author": "作者姓名（未提及留空）",
  "class_info": "班级/课程信息（未提及留空）",
  "theme": "设计主题定位",
  "design_concept": "设计理念与空间叙事概括（100-220字）",
  "style_bible": "全案视觉风格规范：统一光影时段、建筑材质色调、环境氛围与镜头质感描述",
  "overall_pages": [1],
  "nodes": [
    {
      "kind": "overview",
      "title": "全案鸟瞰总览",
      "subtitle": "整体空间格局与动线",
      "description": "该节点的设计内容与空间特征描述",
      "page_nums": [1],
      "t2i_prompt": "高清建筑效果图中文提示词，必须融合 style_bible 风格，画面构图明确，无文字、无水印",
      "i2i_prompt": "基于参考图纸重绘写实摄影级效果图的中文修改指令，保持空间结构与材质一致",
      "video_prompt": "基于首帧的图生视频中文提示词，包含平滑运镜（如缓慢推镜或低空航拍推进）与环境微动（如光影流转、微风树叶摇曳、水波微动），结尾必须写：无文字、无水印、无人物",
      "default_caption": "简练优美的画面解说字幕（15-35字）"
    }
  ]
}

注意：
1. nodes 必须包含且仅包含 1 个 kind="overview"（整体鸟瞰全景）以及 2~6 个 kind="detail"（核心局部节点设计）。
2. 所有提示词均使用专业中文编写，video_prompt 必须包含运镜与环境微动，且结尾严格附带“无文字、无水印、无人物”。`

func buildBatchPrompt(pages []storage.PDFPage, instruction string, isMerge bool, batchSummaries []string) string {
	var b strings.Builder
	if isMerge {
		b.WriteString("以下是同一个学生设计作业分批解析得到的中间 JSON 汇总，请将其合并去重为一份完整的全案 JSON：\n")
		b.WriteString("必须确保合并后只有 1 个 kind=\"overview\" 节点和若干核心 kind=\"detail\" 节点，风格规范 (style_bible) 全案统一。\n")
		for i, s := range batchSummaries {
			fmt.Fprintf(&b, "\n--- 批次 %d 解析结果 ---\n%s\n", i+1, s)
		}
	} else {
		b.WriteString("请结合以下作业 PDF 页面文字与图像内容进行深度解析：\n")
		for _, p := range pages {
			txt := strings.TrimSpace(p.Text)
			if len([]rune(txt)) > 600 {
				txt = string([]rune(txt)[:600]) + "..."
			}
			if txt == "" {
				txt = "（本页无提取文本，请直接依据图像识别）"
			}
			fmt.Fprintf(&b, "\n【第 %d 页文字】\n%s\n", p.PageNum, txt)
		}
	}
	if strings.TrimSpace(instruction) != "" {
		fmt.Fprintf(&b, "\n【用户补充解析要求】\n%s\n", strings.TrimSpace(instruction))
	}
	return b.String()
}
