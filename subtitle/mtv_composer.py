"""纯 CPU MTV 音视频合成模块（FFmpeg 4.2.4 兼容：多镜头剪辑拼接 + YuE2 音乐混流 + ASS 歌词字幕烧录）。"""

from __future__ import annotations

import json
import os
import re
import subprocess
from typing import List, Optional, Tuple

from asr import Cue
from renderer import build_ass

_TAG_LINE_RE = re.compile(r"^\s*\[[^\]]+\]\s*$")
_PAREN_CUE_RE = re.compile(r"^\s*[\(（][^)）]*[\)）]\s*$")


def probe_media_duration(path: str, ffprobe_bin: str = "/usr/bin/ffprobe") -> float:
    """使用 ffprobe 获取音频或视频时长（秒）。"""
    cmd = [
        ffprobe_bin,
        "-v",
        "error",
        "-show_entries",
        "format=duration",
        "-of",
        "json",
        path,
    ]
    res = subprocess.run(cmd, capture_output=True, text=True, check=True)
    data = json.loads(res.stdout or "{}")
    dur = float((data.get("format") or {}).get("duration") or 0.0)
    return max(0.0, dur)


def probe_clip_video(mp4_path: str, ffprobe_bin: str = "/usr/bin/ffprobe") -> Tuple[int, int, float]:
    """探测视频片段宽高与时长（秒）。"""
    cmd = [
        ffprobe_bin,
        "-v",
        "error",
        "-show_entries",
        "format=duration:stream=codec_type,width,height",
        "-of",
        "json",
        mp4_path,
    ]
    res = subprocess.run(cmd, capture_output=True, text=True, check=True)
    data = json.loads(res.stdout or "{}")
    width, height = 1280, 720
    for st in data.get("streams") or []:
        if st.get("codec_type") == "video" and st.get("width") and st.get("height"):
            width = int(st["width"])
            height = int(st["height"])
            break
    dur = float((data.get("format") or {}).get("duration") or 0.0)
    return width, height, max(0.0, dur)


def extract_singable_lines(lyrics: str) -> List[str]:
    """提取适合 MTV 字幕展示的可演唱歌词行，过滤段落标签与舞台说明。"""
    lines: List[str] = []
    for raw in (lyrics or "").replace("\r\n", "\n").split("\n"):
        ln = raw.strip()
        if not ln or _TAG_LINE_RE.match(ln) or _PAREN_CUE_RE.match(ln):
            continue
        lines.append(ln)
    return lines


def build_lyric_cues(
    lyrics: str,
    target_duration: float,
    vocal_start: Optional[float] = None,
    vocal_end: Optional[float] = None,
) -> List[Cue]:
    """根据歌曲时长与人声起止窗口生成时间对齐的歌词字幕 Cue 列表。"""
    lines = extract_singable_lines(lyrics)
    if not lines or target_duration <= 0.5:
        return []

    start_s = 1.2 if target_duration > 4.0 else 0.2
    end_s = max(start_s + 1.0, target_duration - (1.2 if target_duration > 4.0 else 0.2))
    if vocal_start is not None and 0.0 <= vocal_start < target_duration - 1.5:
        start_s = max(0.2, vocal_start)
    if vocal_end is not None and vocal_end > start_s + 1.0:
        end_s = min(target_duration - 0.2, vocal_end)

    span = max(1.0, end_s - start_s)
    weights = [max(4, len(ln)) for ln in lines]
    total_w = float(sum(weights))
    cues: List[Cue] = []
    cursor = start_s
    for idx, ln in enumerate(lines):
        seg = span * (weights[idx] / total_w)
        c_end = end_s if idx == len(lines) - 1 else min(end_s, cursor + seg)
        if c_end <= cursor + 0.15:
            c_end = min(target_duration, cursor + 0.35)
        cues.append(Cue(start=round(cursor, 2), end=round(c_end, 2), text=ln, words=[], zh=ln, en=ln))
        cursor = c_end
    return cues


def _norm_lyric_text(text: str) -> str:
    return re.sub(r"[^0-9a-zA-Z\u4e00-\u9fff]+", "", (text or "").lower())


def _split_asr_to_vocal_slots(asr_cues: List[Cue], max_dur: float) -> List[Cue]:
    """将 Whisper ASR 片段按词级停顿细分为短歌唱窗口，过滤无效/越界片段。"""
    slots: List[Cue] = []
    for c in asr_cues:
        if c.end <= 0.05 or c.start >= max_dur - 0.05:
            continue
        c_st = max(0.0, float(c.start))
        c_ed = min(max_dur, float(c.end))
        words = [w for w in (c.words or []) if (w.text or "").strip() and w.start < max_dur]
        if words and (c_ed - c_st > 8.0 or len(words) > 16):
            buf_txt: List[str] = []
            seg_st = max(0.0, float(words[0].start))
            prev_ed = float(words[0].end)
            for w in words:
                gap = float(w.start) - prev_ed
                if buf_txt and (gap >= 0.65 or prev_ed - seg_st >= 8.0):
                    slots.append(Cue(start=round(seg_st, 2), end=round(min(max_dur, prev_ed), 2), text="".join(buf_txt).strip(), words=[]))
                    buf_txt = []
                    seg_st = max(0.0, float(w.start))
                buf_txt.append(w.text)
                prev_ed = float(w.end)
            if buf_txt:
                slots.append(Cue(start=round(seg_st, 2), end=round(min(max_dur, prev_ed), 2), text="".join(buf_txt).strip(), words=[]))
        else:
            st_real = max(0.0, float(words[0].start)) if words else c_st
            ed_real = min(max_dur, float(words[-1].end)) if words else c_ed
            slots.append(Cue(start=round(st_real, 2), end=round(ed_real, 2), text=(c.text or "").strip(), words=[]))
    return [s for s in slots if s.end - s.start >= 0.15]


def _char_similarity(a: str, b: str) -> float:
    na, nb = _norm_lyric_text(a), _norm_lyric_text(b)
    if not na or not nb:
        return 0.0
    if na == nb:
        return 1.0
    common = sum(min(na.count(ch), nb.count(ch)) for ch in set(na))
    return (2.0 * common) / float(len(na) + len(nb))


def _allocate_lines_across_windows(lines: List[str], windows: List[Tuple[float, float]]) -> List[Cue]:
    """将若干行标准歌词按字数权重精确映射进一系列真实发声时间窗口内（跳过静音间奏）。"""
    valid_w = [(round(st, 2), round(ed, 2)) for st, ed in windows if ed - st >= 0.25]
    if not lines or not valid_w:
        return []
    total_speech = sum(ed - st for st, ed in valid_w)
    weights = [max(3, len(_norm_lyric_text(ln)) or len(ln)) for ln in lines]
    total_w = float(sum(weights))

    def _time_at(speech_offset: float) -> float:
        rem = max(0.0, min(total_speech, speech_offset))
        for st, ed in valid_w:
            span = ed - st
            if rem <= span + 1e-6:
                return st + rem
            rem -= span
        return valid_w[-1][1]

    out: List[Cue] = []
    acc_w = 0.0
    for idx, ln in enumerate(lines):
        st_off = total_speech * (acc_w / total_w)
        acc_w += weights[idx]
        ed_off = total_speech * (acc_w / total_w)
        st = _time_at(st_off)
        ed = _time_at(ed_off)
        if ed <= st + 0.25:
            ed = min(valid_w[-1][1], st + 0.35)
        out.append(Cue(start=round(st, 2), end=round(ed, 2), text=ln, words=[], zh=ln, en=ln))
    return out


def align_lyrics_with_asr(lyrics: str, asr_cues: List[Cue], target_duration: float) -> List[Cue]:
    """用 Whisper 实测人声发声时间窗校准标准歌词时间轴，解决前奏/间奏/节奏漂移问题。"""
    lines = extract_singable_lines(lyrics)
    if not lines or target_duration <= 0.5:
        return []
    slots = _split_asr_to_vocal_slots(asr_cues, target_duration)
    if not slots:
        return build_lyric_cues(lyrics, target_duration)

    n_l, n_s = len(lines), len(slots)
    dp = [[0.0] * (n_s + 1) for _ in range(n_l + 1)]
    choice = [[0] * (n_s + 1) for _ in range(n_l + 1)]
    for i in range(1, n_l + 1):
        for j in range(1, n_s + 1):
            best = dp[i - 1][j]
            ch = 1
            if dp[i][j - 1] > best:
                best = dp[i][j - 1]
                ch = 2
            sim = _char_similarity(lines[i - 1], slots[j - 1].text)
            pos_diff = abs(((i - 0.5) / n_l) - ((j - 0.5) / n_s))
            if sim >= 0.36 and pos_diff <= 0.45:
                sc = dp[i - 1][j - 1] + sim
                if sc > best:
                    best = sc
                    ch = 3
            dp[i][j] = best
            choice[i][j] = ch

    anchors: List[Tuple[int, int]] = []
    i, j = n_l, n_s
    while i > 0 and j > 0:
        c = choice[i][j]
        if c == 3:
            anchors.append((i - 1, j - 1))
            i -= 1
            j -= 1
        elif c == 1:
            i -= 1
        else:
            j -= 1
    anchors.reverse()

    if len(anchors) < 2:
        # 若匹配锚点不足，至少把所有歌词严格分配进 Whisper 检出的真实发声区间内（彻底避开前奏/间奏/尾奏）
        return _apply_vocal_lead_timing(
            _allocate_lines_across_windows(lines, [(s.start, s.end) for s in slots]),
            target_duration,
        )

    result: List[Cue] = []
    prev_l, prev_s = 0, 0
    for a_l, a_s in anchors:
        if a_l > prev_l:
            sub_lines = lines[prev_l:a_l]
            sub_wins = [(s.start, s.end) for s in slots[prev_s:a_s] if s.end > s.start + 0.2]
            if not sub_wins:
                w_st = slots[prev_s - 1].end if prev_s > 0 else slots[0].start
                w_ed = slots[a_s].start
                if w_ed - w_st > 0.35:
                    sub_wins = [(w_st, min(w_ed, w_st + max(1.5, 3.0 * len(sub_lines))))]
                else:
                    sub_wins = [(max(0.0, w_ed - 2.0), w_ed)]
            result.extend(_allocate_lines_across_windows(sub_lines, sub_wins))
        anch_cue = slots[a_s]
        ln = lines[a_l]
        result.append(Cue(start=round(anch_cue.start, 2), end=round(anch_cue.end, 2), text=ln, words=[], zh=ln, en=ln))
        prev_l, prev_s = a_l + 1, a_s + 1

    if prev_l < n_l:
        sub_lines = lines[prev_l:]
        sub_wins = [(s.start, s.end) for s in slots[prev_s:] if s.end > s.start + 0.2]
        if not sub_wins:
            w_st = slots[-1].end
            w_ed = min(target_duration - 0.2, w_st + max(2.0, 3.0 * len(sub_lines)))
            sub_wins = [(min(w_st, target_duration - 0.5), max(w_st + 0.4, w_ed))]
        result.extend(_allocate_lines_across_windows(sub_lines, sub_wins))

    return _apply_vocal_lead_timing(result, target_duration)


def _apply_vocal_lead_timing(cues: List[Cue], target_duration: float, lead_s: float = 1.0) -> List[Cue]:
    """在对应歌声出现前 ~1s 提前展示字幕，并严格跟随实际发声结束同步消失且避免重叠。"""
    if not cues:
        return cues
    for idx, cue in enumerate(cues):
        prev_end = round(cues[idx - 1].end + 0.04, 2) if idx > 0 else 0.0
        new_st = max(prev_end, round(cue.start - lead_s, 2))
        new_ed = min(target_duration, round(cue.end + 0.08, 2))
        if idx + 1 < len(cues):
            next_vocal_st = cues[idx + 1].start
            # 保护当前正唱歌词直至唱完或下一句刚开口瞬间前消失，不被提前 1s 的下一句抢占
            new_ed = min(new_ed, round(max(new_st + 0.3, next_vocal_st - 0.04), 2))
        if new_ed <= new_st + 0.25:
            new_ed = min(target_duration, round(new_st + 0.35, 2))
        cue.start = new_st
        cue.end = new_ed
    return cues


def _build_timeline_clips(
    clip_infos: List[Tuple[str, float]],
    target_duration: float,
    duration_mode: str,
    overlap_s: float = 0.0,
) -> List[Tuple[int, float]]:
    """根据时长模式编排片段索引与截取时长序列；若非必须绝不重复回放前面片段。"""
    if not clip_infos:
        raise ValueError("至少需要 1 个视频片段")
    if duration_mode == "match_video":
        return [(i, dur) for i, (_, dur) in enumerate(clip_infos) if dur > 0.1]

    seq: List[Tuple[int, float]] = []
    acc = 0.0
    idx = 0
    while acc < target_duration - 0.05 and len(seq) < 60:
        clip_idx = idx % len(clip_infos)
        clip_dur = clip_infos[clip_idx][1]
        if clip_dur <= 0.1:
            clip_dur = 5.0
        eff_step = clip_dur - (overlap_s if idx > 0 and clip_dur > overlap_s * 2.5 else 0.0)
        rem = target_duration - acc
        need = clip_dur if eff_step <= rem else min(clip_dur, rem + (overlap_s if idx > 0 else 0.0))
        if need < 0.35 and seq:
            break
        seq.append((clip_idx, round(need, 3)))
        acc += min(eff_step, rem)
        idx += 1
    return seq


def _build_video_filter_graph(
    timeline: List[Tuple[int, float]],
    base_w: int,
    base_h: int,
    transition: str,
) -> Tuple[List[str], str, float]:
    """构建 FFmpeg 4.2.4 兼容的多镜转场滤镜图（支持真融合叠化 crossfade / 黑场 / 闪白 / 硬切）。"""
    filters: List[str] = []
    n = len(timeline)
    xf = 0.5  # 12 frames @ 24fps
    can_xf = (
        transition == "crossfade"
        and n > 1
        and all(round(max(1, round(d * 24.0)) / 24.0, 6) >= xf * 2.5 for _, d in timeline)
    )
    if can_xf:
        cat_labels: List[str] = []
        for i, (src_idx, raw_dur) in enumerate(timeline):
            dur = round(max(1, round(raw_dur * 24.0)) / 24.0, 6)
            base_chain = (
                f"[{src_idx}:v]fps=24,trim=duration={dur:.6f},setpts=PTS-STARTPTS,"
                f"scale={base_w}:{base_h}:force_original_aspect_ratio=increase,"
                f"crop={base_w}:{base_h},setsar=1,format=yuv420p"
            )
            has_in = i > 0
            has_out = i < n - 1
            parts = (1 if has_in else 0) + 1 + (1 if has_out else 0)
            p_labels = [f"[p{i}_{k}]" for k in range(parts)]
            filters.append(f"{base_chain},split={parts}{''.join(p_labels)}")
            p_idx = 0
            in_off = xf if has_in else 0.0
            out_off = xf if has_out else 0.0
            mid_dur = round(dur - in_off - out_off, 6)
            if has_in:
                filters.append(f"{p_labels[p_idx]}trim=start=0:duration={xf:.6f},setpts=PTS-STARTPTS[in_{i}]")
                p_idx += 1
            filters.append(f"{p_labels[p_idx]}trim=start={in_off:.6f}:duration={mid_dur:.6f},setpts=PTS-STARTPTS[mid_{i}]")
            p_idx += 1
            if has_out:
                out_st = round(dur - xf, 6)
                filters.append(f"{p_labels[p_idx]}trim=start={out_st:.6f}:duration={xf:.6f},setpts=PTS-STARTPTS[out_{i}]")
        for i in range(n):
            cat_labels.append(f"[mid_{i}]")
            if i < n - 1:
                filters.append(
                    f"[out_{i}][in_{i + 1}]blend=all_expr='A*(1-T/{xf:.2f})+B*(T/{xf:.2f})':shortest=1[xf_{i}]"
                )
                cat_labels.append(f"[xf_{i}]")
        filters.append(f"{''.join(cat_labels)}concat=n={len(cat_labels)}:v=1:a=0[vcat]")
        total_out_dur = sum(round(max(1, round(d * 24.0)) / 24.0, 6) for _, d in timeline) - (n - 1) * xf
        return filters, "[vcat]", round(total_out_dur, 3)

    v_labels: List[str] = []
    fade_d = 0.45 if transition in {"fade_black", "fade_white", "crossfade"} else 0.0
    fade_col = ":color=white" if transition == "fade_white" else ""
    total_out_dur = 0.0
    for seg_i, (src_idx, raw_seg_dur) in enumerate(timeline):
        seg_dur = round(max(1, round(raw_seg_dur * 24.0)) / 24.0, 6)
        total_out_dur += seg_dur
        lbl = f"[v{seg_i}]"
        chain = (
            f"[{src_idx}:v]fps=24,trim=duration={seg_dur:.6f},setpts=PTS-STARTPTS,"
            f"scale={base_w}:{base_h}:force_original_aspect_ratio=increase,"
            f"crop={base_w}:{base_h},setsar=1,format=yuv420p"
        )
        if fade_d > 0 and seg_dur > fade_d * 2.2:
            if seg_i > 0 or transition in {"fade_black", "fade_white"}:
                chain += f",fade=t=in:st=0:d={fade_d:.2f}{fade_col}"
            if seg_i < n - 1 or transition in {"fade_black", "fade_white"}:
                out_st = max(0.0, seg_dur - fade_d)
                chain += f",fade=t=out:st={out_st:.2f}:d={fade_d:.2f}{fade_col}"
        chain += lbl
        filters.append(chain)
        v_labels.append(lbl)
    filters.append(f"{''.join(v_labels)}concat=n={len(v_labels)}:v=1:a=0[vcat]")
    return filters, "[vcat]", round(total_out_dur, 3)


def compose_mtv(
    clip_paths: List[str],
    audio_path: str,
    output_mp4: str,
    work_dir: str,
    *,
    duration_mode: str = "full_song",
    transition: str = "fade_black",
    burn_lyrics: bool = False,
    lyrics: str = "",
    subtitle_langs: Optional[List[str]] = None,
    subtitle_style: str = "classic",
    asr_engine=None,
    lip_sync: bool = False,
    vocals_path: Optional[str] = None,
    lipsync_engine=None,
    ffmpeg_bin: str = "/usr/bin/ffmpeg",
    ffprobe_bin: str = "/usr/bin/ffprobe",
) -> dict:
    """将多个 MiniMax-H3 视频片段与 YuE2 创作音频合成为完整 MTV MP4。"""
    if not clip_paths:
        raise ValueError("请提供至少 1 个视频片段")
    if not os.path.isfile(audio_path):
        raise FileNotFoundError(f"音频文件不存在: {audio_path}")

    audio_dur = probe_media_duration(audio_path, ffprobe_bin=ffprobe_bin)
    if audio_dur <= 0.2:
        raise ValueError("无法识别歌曲音频时长或音频为空")

    clip_infos: List[Tuple[str, float]] = []
    base_w, base_h = 1280, 720
    for i, cp in enumerate(clip_paths):
        w, h, cdur = probe_clip_video(cp, ffprobe_bin=ffprobe_bin)
        if i == 0:
            base_w = w - (w % 2)
            base_h = h - (h % 2)
        clip_infos.append((cp, max(1.0, cdur)))

    raw_video_total = sum(d for _, d in clip_infos)
    mode = "match_video" if duration_mode == "match_video" else "full_song"
    target_dur = min(audio_dur, raw_video_total) if mode == "match_video" else audio_dur
    xf_overlap = 0.5 if (transition == "crossfade" and len(clip_infos) > 1 and all(d >= 1.25 for _, d in clip_infos)) else 0.0
    if xf_overlap > 0 and mode == "full_song" and (raw_video_total - (len(clip_infos) - 1) * xf_overlap) < target_dur - 0.1 and raw_video_total >= target_dur - 0.1:
        # 避免因扣减交叠时长恰好不够而迫使首段重复播放
        xf_overlap = 0.0
    timeline = _build_timeline_clips(clip_infos, target_dur, mode, overlap_s=xf_overlap)
    eff_trans = "fade_black" if (transition == "crossfade" and xf_overlap == 0.0 and len(clip_infos) > 1) else transition
    filters, v_out, video_out_dur = _build_video_filter_graph(timeline, base_w, base_h, eff_trans)
    effective_dur = round(min(target_dur, video_out_dur), 3)

    ass_path = ""
    cue_count = 0
    if burn_lyrics:
        cues: List[Cue] = []
        singable = extract_singable_lines(lyrics)
        has_zh = any("\u4e00" <= ch <= "\u9fff" for ch in "".join(singable))
        has_en = any(("a" <= ch <= "z") or ("A" <= ch <= "Z") for ch in "".join(singable))
        langs = subtitle_langs or (["en"] if (has_en and not has_zh and singable) else ["zh"])
        asr_cues: List[Cue] = []
        if asr_engine is not None:
            wav_tmp = os.path.join(work_dir, "mtv_asr.wav")
            subprocess.run(
                [ffmpeg_bin, "-y", "-i", audio_path, "-t", f"{effective_dur:.3f}", "-ar", "16000", "-ac", "1", wav_tmp],
                capture_output=True, check=False,
            )
            if os.path.isfile(wav_tmp):
                sing_fn = getattr(asr_engine, "transcribe_singing", None)
                if callable(sing_fn):
                    asr_cues = sing_fn(wav_tmp, lyrics)
                else:
                    asr_langs = ["zh"] if has_zh and not has_en else (["en"] if has_en and not has_zh else [])
                    asr_cues = asr_engine.transcribe(wav_tmp, asr_langs)
        if singable:
            if asr_cues:
                cues = align_lyrics_with_asr(lyrics, asr_cues, effective_dur)
            else:
                cues = build_lyric_cues(lyrics, effective_dur)
        elif asr_cues:
            raw_asr = [
                Cue(start=c.start, end=c.end, text=c.text, words=c.words, zh=c.text, en=c.text)
                for c in asr_cues
            ]
            cues = _apply_vocal_lead_timing(raw_asr, effective_dur)
        if cues:
            cue_count = len(cues)
            ass_text = build_ass(cues, langs, width=base_w, height=base_h, subtitle_style=subtitle_style)
            ass_path = os.path.join(work_dir, "mtv_lyrics.ass")
            with open(ass_path, "w", encoding="utf-8") as f:
                f.write(ass_text)

    cmd = [ffmpeg_bin, "-y"]
    for cp, _ in clip_infos:
        cmd.extend(["-i", cp])
    audio_idx = len(clip_infos)
    cmd.extend(["-i", audio_path])

    threads = max(1, min(16, int(os.getenv("SUBTITLE_FFMPEG_THREADS", "8"))))
    lipsync_frames = 0
    if lip_sync and lipsync_engine is not None and getattr(lipsync_engine, "ready", False):
        stitched_mp4 = os.path.join(work_dir, "mtv_stitched.mp4")
        stitch_cmd = [ffmpeg_bin, "-y"]
        for cp, _ in clip_infos:
            stitch_cmd.extend(["-i", cp])
        stitch_cmd.extend([
            "-filter_complex", ";".join(filters),
            "-map", v_out,
            "-c:v", "libx264", "-preset", "veryfast", "-crf", "16", "-pix_fmt", "yuv420p",
            "-threads", str(threads), "-t", f"{effective_dur:.3f}", "-an", stitched_mp4,
        ])
        sp = subprocess.run(stitch_cmd, cwd=work_dir, capture_output=True, text=True, check=False)
        if sp.returncode != 0 or not os.path.isfile(stitched_mp4):
            raise RuntimeError(f"FFmpeg MTV 画面拼接失败: {(sp.stderr or '')[-800:]}")

        sync_src_audio = vocals_path if (vocals_path and os.path.isfile(vocals_path) and os.path.getsize(vocals_path) > 0) else audio_path
        synced_mp4 = os.path.join(work_dir, "mtv_synced.mp4")
        vid_in = stitched_mp4
        try:
            sync_meta = lipsync_engine.sync_video(
                stitched_mp4, sync_src_audio, synced_mp4, work_dir=work_dir, ffmpeg_bin=ffmpeg_bin
            )
            if os.path.isfile(synced_mp4) and os.path.getsize(synced_mp4) > 0:
                vid_in = synced_mp4
                lipsync_frames = int(sync_meta.get("synced_frames", 0))
        except Exception as exc:
            import logging
            logging.getLogger("srvor-subtitle.mtv").warning("AI 对口型处理失败，已回退原始画面: %s", exc)

        final_filters = []
        v_final_map = "0:v"
        if ass_path:
            final_filters.append(f"[0:v]ass={os.path.basename(ass_path)}[vsub]")
            v_final_map = "[vsub]"
        if mode == "match_video" and effective_dur < audio_dur - 0.5:
            final_filters.append(
                f"[1:a]atrim=duration={effective_dur:.3f},asetpts=PTS-STARTPTS,"
                f"afade=t=out:st={a_fade_st:.2f}:d=1.50[aout]"
            )
        else:
            final_filters.append(f"[1:a]atrim=duration={effective_dur:.3f},asetpts=PTS-STARTPTS[aout]")
        final_cmd = [
            ffmpeg_bin, "-y", "-i", vid_in, "-i", audio_path,
            "-filter_complex", ";".join(final_filters),
            "-map", v_final_map, "-map", "[aout]",
            "-c:v", "libx264", "-preset", "fast", "-crf", "18", "-pix_fmt", "yuv420p",
            "-c:a", "aac", "-b:a", "256k", "-ar", "48000", "-ac", "2",
            "-threads", str(threads), "-t", f"{effective_dur:.3f}", "-movflags", "+faststart", output_mp4,
        ]
        fp = subprocess.run(final_cmd, cwd=work_dir, capture_output=True, text=True, check=False)
        if fp.returncode != 0 or not os.path.isfile(output_mp4):
            raise RuntimeError(f"FFmpeg MTV 终混合成失败: {(fp.stderr or '')[-800:]}")
    else:
        if ass_path:
            filters.append(f"{v_out}ass={os.path.basename(ass_path)}[vsub]")
            v_out = "[vsub]"
        if mode == "match_video" and effective_dur < audio_dur - 0.5:
            filters.append(
                f"[{audio_idx}:a]atrim=duration={effective_dur:.3f},asetpts=PTS-STARTPTS,"
                f"afade=t=out:st={a_fade_st:.2f}:d=1.50[aout]"
            )
        else:
            filters.append(f"[{audio_idx}:a]atrim=duration={effective_dur:.3f},asetpts=PTS-STARTPTS[aout]")

        cmd.extend([
            "-filter_complex", ";".join(filters),
            "-map", v_out,
            "-map", "[aout]",
            "-c:v", "libx264", "-preset", "fast", "-crf", "18", "-pix_fmt", "yuv420p",
            "-c:a", "aac", "-b:a", "256k", "-ar", "48000", "-ac", "2",
            "-threads", str(threads),
            "-t", f"{effective_dur:.3f}",
            "-movflags", "+faststart",
            output_mp4,
        ])
        proc = subprocess.run(cmd, cwd=work_dir, capture_output=True, text=True, check=False)
        if proc.returncode != 0 or not os.path.isfile(output_mp4):
            err_tail = (proc.stderr or "")[-800:]
            raise RuntimeError(f"FFmpeg MTV 合成失败: {err_tail}")

    return {
        "duration_s": effective_dur,
        "width": base_w,
        "height": base_h,
        "clip_count": len(clip_infos),
        "timeline_segments": len(timeline),
        "cue_count": cue_count,
        "lipsync_frames": lipsync_frames,
    }


def extract_lyrics_from_audio(
    audio_path: str,
    work_dir: str,
    asr_engine,
    target_clip_dur: float = 15.0,
) -> dict:
    """从音频提取精确时长，并利用 CPU faster-whisper 按时间窗聚合成结构化分段歌词。"""
    from asr import extract_audio_wav

    dur_s = probe_media_duration(audio_path)
    if dur_s <= 0.1:
        raise ValueError("无法读取音频时长，请确认音频文件未损坏")

    step = max(5.0, min(15.0, float(target_clip_dur or 15.0)))
    wav_path = os.path.join(work_dir, "extract_asr.wav")
    cues: List[Cue] = []
    if asr_engine is not None and extract_audio_wav(audio_path, wav_path):
        sing_fn = getattr(asr_engine, "transcribe_singing", None)
        if callable(sing_fn):
            cues = sing_fn(wav_path, "")
        else:
            cues = asr_engine.transcribe(wav_path, [])

    total_slots = max(1, min(24, int((dur_s + step - 0.1) // step)))
    if dur_s > total_slots * step:
        step = max(5.0, min(15.0, dur_s / float(total_slots)))

    buckets: List[dict] = []
    for i in range(total_slots):
        st = round(i * step, 2)
        ed = round(min(dur_s, (i + 1) * step if i < total_slots - 1 else dur_s), 2)
        buckets.append({"start_s": st, "end_s": ed, "lines": []})

    for c in cues:
        txt = (c.text or "").strip()
        if not txt:
            continue
        mid = (c.start + c.end) / 2.0
        idx = min(total_slots - 1, max(0, int(mid // step)))
        buckets[idx]["lines"].append(txt)

    segments = []
    lyric_blocks: List[str] = []
    for idx, b in enumerate(buckets):
        excerpt = "\n".join(b["lines"]).strip()
        if idx == 0 and not excerpt:
            sec = "[intro]"
        elif idx == len(buckets) - 1 and not excerpt:
            sec = "[outro]"
        elif not excerpt:
            sec = "[bridge]"
        elif idx % 3 == 2:
            sec = "[chorus]"
        else:
            sec = "[verse]"
        seg_dur = max(4.0, min(15.0, round(b["end_s"] - b["start_s"], 1)))
        segments.append({
            "section": sec,
            "start_s": b["start_s"],
            "end_s": b["end_s"],
            "duration": seg_dur,
            "lyric_excerpt": excerpt if excerpt else "(纯音乐/器乐间奏)",
        })
        block_body = excerpt if excerpt else "(纯音乐/器乐间奏)"
        lyric_blocks.append(f"{sec}\n{block_body}")

    return {
        "duration_s": round(dur_s, 3),
        "cue_count": len(cues),
        "formatted_lyrics": "\n\n".join(lyric_blocks),
        "segments": segments,
    }
