"""YuE2-3B 异步音乐任务队列管理器（FIFO 单并发执行、可中止与产物落盘）。"""

from __future__ import annotations

import os
import queue
import tempfile
import threading
import time
import uuid
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, Callable, Dict, List, Optional, Tuple

try:
    from .engine import GenerationCancelledError, encode_audio_bytes, logger
except ImportError:
    from engine import GenerationCancelledError, encode_audio_bytes, logger

MAX_HISTORY_TASKS = 50
TERMINAL_STATUSES = {"completed", "failed", "canceled"}


def _default_task_dir() -> Path:
    env_dir = os.getenv("YUE2_ASYNC_TASK_DIR", "").strip()
    if env_dir:
        return Path(env_dir)
    cache_root = Path("/mnt/data/srvor/cache/yue2")
    if cache_root.is_dir() and os.access(cache_root, os.W_OK):
        return cache_root / "tasks"
    return Path(tempfile.gettempdir()) / "yue2_async_tasks"


@dataclass
class MusicAsyncTask:
    id: str
    params: Dict[str, Any]
    delivery_fmt: str
    as_json: bool
    status: str = "queued"
    stage: str = "queued"
    abc_tokens: int = 0
    semantic_tokens: int = 0
    waiting_for_video: bool = False
    created_at: float = field(default_factory=time.time)
    started_at: Optional[float] = None
    completed_at: Optional[float] = None
    duration_s: Optional[float] = None
    sample_rate: Optional[int] = None
    truncated: Optional[bool] = None
    abc: Optional[str] = None
    elapsed_ms: Optional[int] = None
    error: Optional[str] = None
    audio_path: Optional[Path] = None
    cancel_event: threading.Event = field(default_factory=threading.Event, repr=False)

    def to_dict(self, queue_position: int = 0) -> Dict[str, Any]:
        now = time.time()
        elapsed_s: Optional[float] = None
        if self.started_at is not None:
            end_ts = self.completed_at if self.completed_at is not None else now
            elapsed_s = round(max(0.0, end_ts - self.started_at), 2)
        return {
            "id": self.id,
            "object": "music.task",
            "model": "YuE2-3B",
            "status": self.status,
            "stage": self.stage,
            "queue_position": queue_position if self.status == "queued" else 0,
            "abc_tokens": self.abc_tokens,
            "semantic_tokens": self.semantic_tokens,
            "waiting_for_video": self.waiting_for_video,
            "format": self.delivery_fmt,
            "as_json": self.as_json,
            "created_at": round(self.created_at, 3),
            "started_at": round(self.started_at, 3) if self.started_at is not None else None,
            "completed_at": round(self.completed_at, 3) if self.completed_at is not None else None,
            "elapsed_s": elapsed_s,
            "elapsed_ms": self.elapsed_ms,
            "duration_s": self.duration_s,
            "sample_rate": self.sample_rate,
            "truncated": self.truncated,
            "abc": self.abc,
            "error": self.error,
            "content_url": f"/v1/music/tasks/{self.id}/content",
        }


class MusicTaskManager:
    """单工作线程 FIFO 音乐异步任务队列管理器，支持实时进度、视频避让及安全取消。"""

    def __init__(
        self,
        engine_getter: Callable[[], Any],
        task_dir: Optional[Path] = None,
        max_history: int = MAX_HISTORY_TASKS,
    ) -> None:
        self._engine_getter = engine_getter
        self._task_dir = Path(task_dir) if task_dir is not None else _default_task_dir()
        self._task_dir.mkdir(parents=True, exist_ok=True)
        self._max_history = max(5, int(max_history))
        self._lock = threading.Lock()
        self._tasks: Dict[str, MusicAsyncTask] = {}
        self._order: List[str] = []
        self._queue: queue.Queue[Optional[str]] = queue.Queue()
        self._stop_event = threading.Event()
        self._worker = threading.Thread(target=self._worker_loop, name="yue2-async-worker", daemon=True)
        self._worker.start()

    def submit(self, *, params: Dict[str, Any], delivery_fmt: str, as_json: bool) -> Dict[str, Any]:
        tid = f"music_task_{uuid.uuid4().hex[:12]}"
        task = MusicAsyncTask(
            id=tid,
            params=dict(params),
            delivery_fmt=delivery_fmt,
            as_json=as_json,
        )
        with self._lock:
            self._tasks[tid] = task
            self._order.append(tid)
            self._prune_locked()
            qpos = self._queue_position_locked(tid)
            snap = task.to_dict(queue_position=qpos)
        self._queue.put(tid)
        logger.info("[%s] 异步音乐任务入队 queue_position=%d fmt=%s", tid, qpos, delivery_fmt)
        return snap

    def _queue_position_locked(self, tid: str) -> int:
        pos = 0
        for oid in self._order:
            t = self._tasks.get(oid)
            if t is None or t.status != "queued":
                continue
            pos += 1
            if oid == tid:
                return pos
        return 0

    def _prune_locked(self) -> None:
        while len(self._order) > self._max_history:
            victim_id: Optional[str] = None
            for oid in self._order:
                t = self._tasks.get(oid)
                if t is not None and t.status in TERMINAL_STATUSES:
                    victim_id = oid
                    break
            if victim_id is None:
                break
            self._remove_task_locked(victim_id)

    def _remove_task_locked(self, tid: str) -> None:
        t = self._tasks.pop(tid, None)
        self._order = [x for x in self._order if x != tid]
        if t is not None and t.audio_path is not None:
            try:
                t.audio_path.unlink(missing_ok=True)
            except OSError:
                pass

    def get_task(self, tid: str) -> Optional[Dict[str, Any]]:
        with self._lock:
            t = self._tasks.get(tid)
            if t is None:
                return None
            return t.to_dict(queue_position=self._queue_position_locked(tid))

    def list_tasks(self, *, status: Optional[str] = None, limit: int = 50) -> List[Dict[str, Any]]:
        with self._lock:
            out: List[Dict[str, Any]] = []
            for oid in reversed(self._order):
                t = self._tasks.get(oid)
                if t is None:
                    continue
                if status and t.status != status:
                    continue
                out.append(t.to_dict(queue_position=self._queue_position_locked(oid)))
                if len(out) >= limit:
                    break
            return out

    def queue_summary(self) -> Dict[str, Any]:
        with self._lock:
            active_task: Optional[Dict[str, Any]] = None
            queued_tasks: List[Dict[str, Any]] = []
            qpos = 0
            for oid in self._order:
                t = self._tasks.get(oid)
                if t is None:
                    continue
                if t.status == "running":
                    active_task = t.to_dict(queue_position=0)
                elif t.status == "queued":
                    qpos += 1
                    queued_tasks.append(t.to_dict(queue_position=qpos))
            return {
                "running_count": 1 if active_task is not None else 0,
                "queued_count": len(queued_tasks),
                "active_task": active_task,
                "queued_tasks": queued_tasks,
            }


    def cancel_task(self, tid: str, *, delete_finished: bool = False) -> Optional[Dict[str, Any]]:
        with self._lock:
            t = self._tasks.get(tid)
            if t is None:
                return None
            if t.status in TERMINAL_STATUSES:
                snap = t.to_dict(queue_position=0)
                if delete_finished:
                    self._remove_task_locked(tid)
                return snap
            t.cancel_event.set()
            if t.status == "queued":
                t.status = "canceled"
                t.stage = "canceled"
                t.completed_at = time.time()
                t.error = "任务在排队期间已取消"
                snap = t.to_dict(queue_position=0)
                if delete_finished:
                    self._remove_task_locked(tid)
                return snap
            return t.to_dict(queue_position=0)

    def get_content(self, tid: str) -> Tuple[Dict[str, Any], Optional[bytes]]:
        with self._lock:
            t = self._tasks.get(tid)
            if t is None:
                raise KeyError(tid)
            snap = t.to_dict(queue_position=self._queue_position_locked(tid))
            audio_path = t.audio_path
        if snap["status"] != "completed":
            return snap, None
        if audio_path is None or not audio_path.is_file():
            raise FileNotFoundError(f"任务 {tid} 音频文件已失效或不存在")
        return snap, audio_path.read_bytes()

    def _on_engine_progress(self, tid: str, prog: Dict[str, Any]) -> None:
        with self._lock:
            t = self._tasks.get(tid)
            if t is None or t.status != "running":
                return
            if "stage" in prog and prog["stage"]:
                t.stage = str(prog["stage"])
            if "abc_tokens" in prog:
                t.abc_tokens = int(prog["abc_tokens"])
            if "semantic_tokens" in prog:
                t.semantic_tokens = int(prog["semantic_tokens"])
            if "waiting_for_video" in prog:
                t.waiting_for_video = bool(prog["waiting_for_video"])

    def _execute_task(self, tid: str) -> None:
        with self._lock:
            t = self._tasks.get(tid)
            if t is None or t.status != "queued":
                return
            if t.cancel_event.is_set():
                t.status = "canceled"
                t.stage = "canceled"
                t.completed_at = time.time()
                t.error = "任务在排队期间已取消"
                return
            t.status = "running"
            t.stage = "abc"
            t.started_at = time.time()
            params = dict(t.params)
            fmt = t.delivery_fmt
            cancel_fn = t.cancel_event.is_set

        eng = self._engine_getter()
        try:
            res = eng.generate(
                **params,
                cancelled=cancel_fn,
                on_progress=lambda p: self._on_engine_progress(tid, p),
                req_id=tid,
            )
            if cancel_fn():
                raise GenerationCancelledError("任务在编码前已取消")
            with self._lock:
                cur = self._tasks.get(tid)
                if cur is not None:
                    cur.stage = "encoding"
                    cur.waiting_for_video = False
            audio_bytes = encode_audio_bytes(res.audio, res.sample_rate, fmt)
            out_path = self._task_dir / f"{tid}.{fmt}"
            tmp_path = self._task_dir / f".{tid}.{fmt}.tmp"
            tmp_path.write_bytes(audio_bytes)
            os.replace(tmp_path, out_path)
            with self._lock:
                cur = self._tasks.get(tid)
                if cur is not None:
                    cur.status = "completed"
                    cur.stage = "completed"
                    cur.waiting_for_video = False
                    cur.completed_at = time.time()
                    cur.duration_s = res.duration_s
                    cur.sample_rate = res.sample_rate
                    cur.truncated = res.truncated
                    cur.abc = res.abc
                    cur.elapsed_ms = res.elapsed_ms
                    cur.audio_path = out_path
        except (GenerationCancelledError, InterruptedError) as exc:
            logger.warning("[%s] 异步音乐任务已取消: %s", tid, exc)
            with self._lock:
                cur = self._tasks.get(tid)
                if cur is not None:
                    cur.status = "canceled"
                    cur.stage = "canceled"
                    cur.waiting_for_video = False
                    cur.completed_at = time.time()
                    cur.error = str(exc) or "任务已取消"
        except Exception as exc:
            logger.exception("[%s] 异步音乐任务执行失败: %s", tid, exc)
            with self._lock:
                cur = self._tasks.get(tid)
                if cur is not None:
                    cur.status = "failed"
                    cur.stage = "failed"
                    cur.waiting_for_video = False
                    cur.completed_at = time.time()
                    cur.error = str(exc) or type(exc).__name__

    def _worker_loop(self) -> None:
        while not self._stop_event.is_set():
            try:
                tid = self._queue.get(timeout=0.5)
            except queue.Empty:
                continue
            if tid is None:
                self._queue.task_done()
                break
            try:
                self._execute_task(tid)
            finally:
                self._queue.task_done()

    def shutdown(self, timeout: float = 2.0) -> None:
        self._stop_event.set()
        with self._lock:
            for t in self._tasks.values():
                if t.status in {"queued", "running"}:
                    t.cancel_event.set()
        self._queue.put(None)
        if self._worker.is_alive():
            self._worker.join(timeout=timeout)
