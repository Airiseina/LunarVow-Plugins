"""Nonblocking 30s control loop with durable configuration and command outbox."""
from __future__ import annotations

import copy
import logging
import time
from datetime import datetime, timedelta
from threading import Event, Lock, RLock, Thread

from .config import BJ, ConfigError
from .client import CommandRejected, PushError

LOG = logging.getLogger(__name__)
HEARTBEAT_SECONDS = 30


def next_run(now, times):
    options = []
    for clock in times:
        hour, minute = map(int, clock.split(":"))
        due = now.replace(hour=hour, minute=minute, second=0, microsecond=0)
        options.append(due if due > now else due + timedelta(days=1))
    return min(options)


class Runtime:
    def __init__(self, client, state, manifest, normalize, action):
        self.client, self.state, self.manifest = client, state, manifest
        self.normalize, self.action = normalize, action
        self.defaults = {k: copy.deepcopy(v["default"]) for k, v in manifest["config_schema"].items()}
        self.guard, self.job_lock = RLock(), Lock()
        self.stop = Event()
        self.workers = []
        self.retry_finish_at = 0
        self.enabled, self.version = client is None, -1
        self.values = self.normalize(copy.deepcopy(self.defaults))
        self.due = next_run(datetime.now(BJ), self.values["schedule_times"])
        saved = state.remote_config()
        if saved:
            if saved["config_version"] == -1:
                # Local defaults retained after an invalid first registration.
                self.values = self.normalize(self.defaults | saved["config_values"])
                self.enabled = saved["enabled"]
            else:
                self.apply(saved)
            self.due = next_run(datetime.now(BJ), self.values["schedule_times"])

    def snapshot(self):
        with self.guard:
            return copy.deepcopy(self.values)

    def is_enabled(self):
        with self.guard:
            return self.enabled

    def apply(self, response, now=None):
        with self.guard:
            version = response.get("config_version")
            enabled = response.get("enabled")
            if type(version) is not int or version < 0 or type(enabled) is not bool:
                raise ConfigError("远程配置版本或启用状态无效")
            if version < self.version:
                return  # A delayed response must not revert an HTTP config update.
            changed = version != self.version
            remote_values = response.get("config_values")
            if remote_values is not None and not isinstance(remote_values, dict):
                raise ConfigError("config_values 须为对象")
            # null/missing carries no replacement values; preserve the last valid snapshot.
            values = self.values
            if changed and (remote_values is not None or self.version < 0):
                values = self.normalize(self.defaults | (response.get("config_values") or {}))
            self.state.save_config(version, enabled, values)
            was_enabled = self.enabled
            self.enabled, self.version, self.values = enabled, version, values
            if changed or enabled != was_enabled:
                self.due = next_run(now or datetime.now(BJ), values["schedule_times"])

    def apply_remote(self, response):
        """Reject bad business values without losing enabled changes or claimed commands."""
        try:
            self.apply(response)
        except ValueError as exc:
            reason = str(exc) if isinstance(exc, ConfigError) else "配置字段格式无效"
            LOG.warning("远程配置校验失败：%s；保留上一份有效配置，继续处理命令", reason)
            with self.guard:
                version = response.get("config_version")
                enabled = response.get("enabled")
                if type(version) is int and version < self.version:
                    return
                if type(enabled) is bool:
                    if enabled != self.enabled:
                        self.due = next_run(datetime.now(BJ), self.values["schedule_times"])
                    self.enabled = enabled
                    self.state.save_config(self.version, enabled, self.values)

    def execute(self, cid, action_id, payload=None, *, background=False, scheduled=False, clock=None, ack_on_complete=False):
        cid = str(cid)
        with self.guard:
            if not self.state.claim_command(cid, ack_on_complete=ack_on_complete):
                return self.state.command(cid)
            if self.client is None and action_id == "run_now":
                result = {"state": "failed", "result": "尚未配置 LUNARVOW_PLUGIN_TOKEN，无法向 LunarVow 推送"}
            elif not self.enabled:
                result = {"state": "failed", "result": "插件已停用，跳过执行"}
            elif action_id not in {a["id"] for a in self.manifest["actions"]}:
                result = {"state": "failed", "result": "不支持的操作"}
            elif not self.job_lock.acquire(blocking=False):
                result = {"state": "failed", "result": "当前已有简报任务正在运行"}
            else:
                result = None
                values = self.snapshot()
            if result:
                self.state.complete_command(cid, **result)
                return result

        def work():
            try:
                if not self.is_enabled():
                    result = {"state": "failed", "result": "插件已停用，跳过执行"}
                else:
                    message = self.action(action_id, values, payload or {}, scheduled, clock)
                    result = {"state": "completed", "result": message}
            except Exception:
                # Never serialize exceptions: URLs and API responses may contain secrets.
                LOG.error("插件操作失败：%s", action_id)
                result = {"state": "failed", "result": "操作失败，请检查信源、模型配置与插件连接"}
            finally:
                self.job_lock.release()
            self.state.complete_command(cid, **result)

        if background:
            with self.guard:
                self.workers = [w for w in self.workers if w.is_alive()]
                thread = Thread(target=work, name="briefing-job", daemon=False)
                self.workers.append(thread)
                thread.start()
            return {"state": "running", "result": "任务已启动"}
        work()
        return self.state.command(cid)

    def flush(self):
        if self.client is None:
            return
        if time.monotonic() < self.retry_finish_at:
            return
        for cid, result in self.state.command_outbox():
            if cid.startswith("schedule:"):
                self.state.ack_command(cid)
                continue
            try:
                self.client.finish_command(cid, **result)
                self.state.ack_command(cid)
            except CommandRejected:
                LOG.warning("命令回执已在服务端结束或不存在，跳过该条回执")
                self.state.ack_command(cid)
                continue
            except PushError:
                self.retry_finish_at = time.monotonic() + HEARTBEAT_SECONDS
                LOG.warning("命令回执暂未送达，30秒后重试")
                break

    def heartbeat_once(self):
        if self.client is None:
            return
        response = self.client.heartbeat("running" if self.job_lock.locked() else "ready", "简报任务执行中" if self.job_lock.locked() else "等待下一次推送")
        self.apply_remote(response)
        self.client.reconcile(self.state)
        for command in response.get("pending_commands", []):
            if isinstance(command, dict) and command.get("id") is not None:
                self.execute(command["id"], command.get("action_id"), command.get("payload"), background=True)
                # A resent completed command gets its cached receipt again.
                cached = self.state.command(command["id"])
                if cached and cached["state"] != "running":
                    self.state.complete_command(command["id"], **cached)
        self.retry_finish_at = 0
        self.flush()

    def scheduled_tick(self, now=None):
        if self.client is None:
            return
        now = now or datetime.now(BJ)
        with self.guard:
            if now < self.due:
                return
            due = self.due
            self.due = next_run(now, self.values["schedule_times"])
            if not self.enabled or now - due > timedelta(minutes=10):
                return
            clock = due.strftime("%H:%M")
            key = f"schedule:{due.date()}:{clock}"
            self.execute(key, "run_now", {"scheduled_at": due.isoformat()}, background=True, scheduled=True, clock=clock)

    def serve(self):
        registered = False
        next_heartbeat = 0
        try:
            if self.client is None:
                LOG.info("HTTP 控制面已就绪；尚未配置 LUNARVOW_PLUGIN_TOKEN，待在 LunarVow 完成 HTTP 接入后填入 Token 并重启即可启用心跳与推送")
                while not self.stop.wait(.25):
                    pass
                return
            while not self.stop.is_set():
                if time.monotonic() >= next_heartbeat:
                    next_heartbeat = time.monotonic() + HEARTBEAT_SECONDS
                    try:
                        if not registered:
                            self.apply_remote(self.client.register(self.manifest))
                            registered = True
                        self.heartbeat_once()
                    except (PushError, ValueError, TypeError):
                        LOG.warning("插件控制面暂不可用，30秒后重试")
                if registered:
                    self.scheduled_tick()
                self.flush()
                self.stop.wait(.25)
        finally:
            self.close()

    def close(self):
        self.stop.set()
        for worker in self.workers:
            worker.join()
