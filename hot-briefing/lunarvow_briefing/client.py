from __future__ import annotations

import base64
import binascii
import json
import logging
from datetime import datetime
from urllib.parse import quote

import requests

from .config import Settings, http_url
from .net import endpoint, session_for

LOG = logging.getLogger(__name__)


class PushError(RuntimeError):
    pass


class CommandRejected(PushError):
    """The server has already closed or does not know this command."""
    pass


class PluginDisabled(PushError):
    pass


def validate_payload(payload: dict) -> bytes:
    try:
        body = json.dumps(payload, ensure_ascii=False, separators=(",", ":"), allow_nan=False).encode("utf-8")
        if len(body) > 16 << 20:
            raise ValueError("简报 JSON 超过16 MiB上限")
        summary = json.dumps(payload["summary_json"], ensure_ascii=False).casefold()
        if "base64://" in summary or "data:image/" in summary:
            raise ValueError("summary_json 禁止内嵌图片")
        if payload["trigger_kind"] not in {"scheduled", "manual"} or not payload["idempotency_key"]:
            raise ValueError("推送幂等键或触发类型无效")
        if type(payload["item_count"]) is not int or payload["item_count"] < 1:
            raise ValueError("条数须为正整数")
        if not isinstance(payload["nodes"], list) or not payload["nodes"]:
            raise ValueError("nodes 须为非空列表")
        count = 0
        for node in payload["nodes"]:
            if not isinstance(node.get("name"), str) or not isinstance(node.get("text"), str):
                raise ValueError("节点缺少名称或正文")
            images = node.get("images", [])
            if not isinstance(images, list):
                raise ValueError("images 须为列表")
            for encoded in images:
                count += 1
                if not isinstance(encoded, str):
                    raise ValueError("图片须为字符串")
                if encoded.startswith("base64://"):
                    if len(base64.b64decode(encoded[9:], validate=True)) > 2 << 20:
                        raise ValueError("单张图片超过2 MiB")
                elif not http_url(encoded):
                    raise ValueError("图片须为base64://或HTTP(S)地址")
        if count > 15:
            raise ValueError("总图片超过15张")
        if not isinstance(payload["title"], str) or not isinstance(payload["fallback_text"], str):
            raise ValueError("标题及降级正文须为文本")
        return body
    except (KeyError, TypeError, AttributeError, ValueError, binascii.Error):
        raise PushError("推送载荷无效：检查必填字段、16 MiB正文、15图/单图2 MiB与纯文本归档") from None


class LunarVow:
    def __init__(self, settings: Settings):
        if not http_url(settings.cloud_url) or not settings.plugin_token or not settings.plugin_id:
            raise PushError("请配置 LUNARVOW_BASE_URL、LUNARVOW_PLUGIN_ID 与 LUNARVOW_PLUGIN_TOKEN")
        self.base = settings.cloud_url
        self.plugin_id = settings.plugin_id
        self.settings = settings
        self.session = session_for(self.base, settings.cloud_proxy)
        self.session.headers["Authorization"] = "Bearer " + settings.plugin_token

    def close(self):
        self.session.close()

    def request(self, method, path, payload=None, *, push=False):
        body = validate_payload(payload) if push else (json.dumps(payload, ensure_ascii=False).encode("utf-8") if payload is not None else None)
        for attempt in range(2 if push else 1):
            try:
                response = self.session.request(method, endpoint(self.base, "api/plugins/v1/" + path),
                                                data=body, headers={"Content-Type": "application/json"},
                                                timeout=(6, 60 if push else 15), allow_redirects=False)
                if push and response.status_code >= 500 and attempt == 0:
                    continue
                if push and response.status_code == 409:
                    raise PluginDisabled("插件已在管理面板停用，本轮跳过")
                if response.status_code in {400, 404} and path.startswith("commands/") and path.endswith("/finish"):
                    raise CommandRejected("命令已结束或不存在")
                if response.status_code not in {200, 201, 202}:
                    raise PushError(f"插件接口暂不可用：HTTP {response.status_code}")
                result = response.json()
                if not isinstance(result, dict):
                    raise ValueError()
                return result
            except requests.RequestException:
                if push and attempt == 0:
                    continue
                raise PushError("插件接口超时或连接失败") from None
            except ValueError:
                raise PushError("插件接口返回了无效 JSON") from None

    def register(self, manifest=None) -> dict:
        if manifest is None:
            from .manifest import manifest as build_manifest
            from .config import load_config
            from pathlib import Path
            manifest = build_manifest(self.settings, load_config(Path(__file__).resolve().parent.parent / "config/sections.yaml"))
        return self.request("POST", "register", manifest)

    def heartbeat(self, status="ready", summary="等待下一次推送") -> dict:
        return self.request("POST", "heartbeat", {"plugin_id": self.plugin_id, "status": status, "summary": summary})

    def finish_command(self, cid, state, result):
        return self.request("POST", "commands/" + quote(str(cid), safe="") + "/finish", {"state": state, "result": result})

    def push(self, payload: dict) -> dict:
        result = self.request("POST", "push", payload, push=True)
        if type(result.get("run_id")) is not int or result["run_id"] <= 0 or not isinstance(result.get("state"), str) or type(result.get("duplicate")) is not bool:
            raise PushError("推送响应格式无效")
        return result

    def runs(self):
        result = self.request("GET", "runs")
        if not isinstance(result.get("runs"), list):
            raise PushError("送达回执格式无效")
        return result["runs"][:20]

    def reconcile(self, state):
        pending = state.pending()
        settled = 0
        if not pending:
            return settled
        try:
            runs = {str(run.get("id", run.get("run_id"))): run for run in self.runs() if isinstance(run, dict)}
            for key, run_id, keys in pending:
                run = runs.get(str(run_id))
                if not run:
                    continue
                confirmed = any(r.get("state") == "confirmed" for r in (run.get("delivery_report") or []) if isinstance(r, dict))
                if confirmed or run.get("state") in {"failed", "empty"}:
                    stamp = run.get("finished_at") or run.get("created_at")
                    try:
                        sent_at = datetime.fromisoformat(stamp.replace("Z", "+00:00")).timestamp() if isinstance(stamp, str) else None
                    except ValueError:
                        sent_at = None
                    state.settle(key, keys, confirmed, sent_at)
                    settled += 1
        except (PushError, TypeError, AttributeError):
            LOG.warning("送达回执暂不可查询，保留待核对指纹")
        return settled

    def matches_archive(self, run_id, payload):
        try:
            return any(str(run.get("id", run.get("run_id"))) == str(run_id) and run.get("summary_json") == payload["summary_json"]
                       for run in self.runs() if isinstance(run, dict))
        except (PushError, TypeError, AttributeError):
            return False
