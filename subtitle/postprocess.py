"""字幕断句切分与 Qwen3.8 LLM 校对翻译模块。"""

from __future__ import annotations

import json
import logging
import os
import re
import urllib.error
import urllib.request
from typing import Dict, List, Optional

from asr import Cue, WordTiming

logger = logging.getLogger("srvor-subtitle")

_THINK_RE = re.compile(r"(?is)<think>.*?</think>")
_FENCE_RE = re.compile(r"^```(?:json)?\s*|\s*```$", re.IGNORECASE)
_PUNCT_BREAKS = set("，。！？；：,.!?;:")


def visual_width(text: str) -> int:
    """估算文本视觉宽度：CJK 全角字符计 2，ASCII 计 1。"""
    return sum(2 if ord(ch) > 127 else 1 for ch in text)


def _join_words(words: List[WordTiming]) -> str:
    """拼接词级片段，英文词之间自动补空格，中文字符紧贴拼接。"""
    out = ""
    for w in words:
        tok = w.text.strip()
        if not tok:
            continue
        if not out:
            out = tok
        elif ord(out[-1]) <= 127 and ord(tok[0]) <= 127 and tok[0] not in ",.!?;:'\")]}":
            out += " " + tok
        else:
            out += tok
    return out.strip()


def split_cues(raw_cues: List[Cue], max_width: int = 34, max_dur: float = 4.5) -> List[Cue]:
    """按词级时间戳、标点停顿与阅读宽度切分字幕，并保证时间轴不重叠。"""
    result: List[Cue] = []
    for cue in raw_cues:
        words = cue.words or [WordTiming(start=cue.start, end=cue.end, text=cue.text)]
        buf: List[WordTiming] = []
        for idx, w in enumerate(words):
            if buf:
                gap = w.start - buf[-1].end
                cand = _join_words(buf + [w])
                dur = w.end - buf[0].start
                if gap > 0.45 or visual_width(cand) > max_width or dur > max_dur:
                    txt = _join_words(buf)
                    if txt:
                        result.append(Cue(start=buf[0].start, end=max(buf[0].start + 0.35, buf[-1].end), text=txt, words=list(buf)))
                    buf = []
            buf.append(w)
            is_last = idx == len(words) - 1
            if not is_last and w.text and w.text[-1] in _PUNCT_BREAKS and visual_width(_join_words(buf)) >= 14:
                txt = _join_words(buf)
                if txt:
                    result.append(Cue(start=buf[0].start, end=max(buf[0].start + 0.35, buf[-1].end), text=txt, words=list(buf)))
                buf = []
        if buf:
            txt = _join_words(buf)
            if txt:
                result.append(Cue(start=buf[0].start, end=max(buf[0].start + 0.35, buf[-1].end), text=txt, words=list(buf)))

    for i in range(len(result) - 1):
        if result[i].end > result[i + 1].start:
            result[i].end = max(result[i].start + 0.2, result[i + 1].start - 0.02)
    return result


def _detect_model(llm_base_url: str, timeout_s: float = 2.0) -> str:
    try:
        req = urllib.request.Request(f"{llm_base_url}/v1/models", method="GET")
        with urllib.request.urlopen(req, timeout=timeout_s) as resp:
            data = json.loads(resp.read().decode("utf-8"))
            items = data.get("data") or []
            if items and items[0].get("id"):
                return str(items[0]["id"]).strip()
    except Exception:
        pass
    return os.getenv("SUBTITLE_LLM_MODEL", "qwen3.8-27b")


def parse_llm_items(raw_content: str, expected_count: int) -> Optional[List[Dict[str, object]]]:
    """解析 LLM 输出的 JSON 数组；条数或结构不合法返回 None。"""
    cleaned = _THINK_RE.sub("", raw_content or "").strip()
    cleaned = _FENCE_RE.sub("", cleaned).strip()
    start = cleaned.find("[")
    end = cleaned.rfind("]")
    if start < 0 or end <= start:
        return None
    try:
        arr = json.loads(cleaned[start : end + 1])
    except json.JSONDecodeError:
        return None
    if not isinstance(arr, list) or len(arr) != expected_count:
        return None
    if not all(isinstance(x, dict) for x in arr):
        return None
    return arr


def _apply_fallback(cues: List[Cue], langs: List[str]) -> List[Cue]:
    for c in cues:
        if "zh" in langs and not c.zh:
            c.zh = c.text
        if "en" in langs and not c.en:
            c.en = c.text if langs == ["en"] else ""
    return cues


def refine_and_translate(
    cues: List[Cue],
    langs: List[str],
    prompt: str = "",
    llm_base_url: Optional[str] = None,
    timeout_s: float = 25.0,
) -> List[Cue]:
    """调用本地 Qwen3.8-27B 对字幕进行错别字校对与中英互译，失败时自动降级保留原文。"""
    if not cues:
        return cues
    base = (llm_base_url or os.getenv("SUBTITLE_LLM_URL", "http://127.0.0.1:29101")).rstrip("/")
    if not base:
        return _apply_fallback(cues, langs)

    items_in = [{"id": idx + 1, "text": c.text} for idx, c in enumerate(cues)]
    need_zh, need_en = "zh" in langs, "en" in langs
    fields_desc = '{"id": 1, "zh": "简体中文", "en": "English"}' if (need_zh and need_en) else (
        '{"id": 1, "zh": "简体中文"}' if need_zh else '{"id": 1, "en": "Natural English"}'
    )
    sys_prompt = (
        "你是专业视频字幕校对与翻译专家。请结合视频上下文修正语音识别的同音错别字、标点与断句，"
        f"并严格返回与输入条目数量完全一致的 JSON 数组，每项格式为 {fields_desc}。"
        "中文必须使用简洁规范的简体中文；英文必须地道自然且精炼。"
        "严禁合并或拆分条目，严禁输出任何解释或 Markdown 包裹。"
    )
    user_payload = {"video_prompt": (prompt or "").strip()[:500], "subtitles": items_in}
    body = json.dumps(
        {
            "model": _detect_model(base),
            "messages": [
                {"role": "system", "content": sys_prompt},
                {"role": "user", "content": json.dumps(user_payload, ensure_ascii=False)},
            ],
            "temperature": 0.2,
            "max_tokens": 1536,
            "stream": False,
            "chat_template_kwargs": {"enable_thinking": False},
        },
        ensure_ascii=False,
    ).encode("utf-8")

    try:
        req = urllib.request.Request(
            f"{base}/v1/chat/completions",
            data=body,
            headers={"Content-Type": "application/json"},
            method="POST",
        )
        with urllib.request.urlopen(req, timeout=timeout_s) as resp:
            out = json.loads(resp.read().decode("utf-8"))
        content = out["choices"][0]["message"]["content"]
        parsed = parse_llm_items(content, len(cues))
        if not parsed:
            logger.warning("LLM 字幕校对输出格式/条数不匹配，自动回退 ASR 原文")
            return _apply_fallback(cues, langs)
        for idx, item in enumerate(parsed):
            if need_zh:
                cues[idx].zh = str(item.get("zh") or cues[idx].text).strip()
            if need_en:
                cues[idx].en = str(item.get("en") or (cues[idx].text if not need_zh else "")).strip()
        return cues
    except (OSError, TimeoutError, KeyError, IndexError, ValueError, json.JSONDecodeError) as exc:
        logger.warning("LLM 字幕校对不可用，自动回退 ASR 原文: %s", exc)
        return _apply_fallback(cues, langs)
