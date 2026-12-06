"""Optional HTTP control plane; shares the exact durable command execution path."""
from __future__ import annotations

import hmac
import json
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import unquote, urlsplit

from .config import ConfigError


def create_server(runtime, settings):
    class Handler(BaseHTTPRequestHandler):
        def setup(self):
            super().setup()
            self.connection.settimeout(10)

        def log_message(self, *_):
            pass  # Do not log paths, headers, payloads or secrets.

        def reply(self, status, data):
            body = json.dumps(data, ensure_ascii=False).encode("utf-8")
            self.send_response(status)
            self.send_header("Content-Type", "application/json; charset=utf-8")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def authorized(self):
            expected = "Bearer " + settings.server_token
            if settings.server_token and not hmac.compare_digest(self.headers.get("Authorization", "").encode(), expected.encode()):
                self.reply(401, {"error": "控制面认证失败"})
                return False
            return True

        def body(self):
            length = int(self.headers.get("Content-Length", "0"))
            if not 0 < length <= 1 << 20:
                raise ValueError()
            value = json.loads(self.rfile.read(length))
            if not isinstance(value, dict):
                raise ValueError()
            return value

        def do_GET(self):
            if not self.authorized():
                return
            if urlsplit(self.path).path == "/manifest":
                self.reply(200, runtime.manifest)
            else:
                self.reply(404, {"error": "未知接口"})

        def do_PUT(self):
            if not self.authorized():
                return
            if urlsplit(self.path).path != "/config":
                self.reply(404, {"error": "未知接口"})
                return
            try:
                runtime.apply(self.body())
                self.reply(200, {"enabled": runtime.is_enabled(), "config_version": runtime.version})
            except ConfigError as exc:
                self.reply(400, {"error": str(exc)})
            except (ValueError, TypeError, KeyError):
                self.reply(400, {"error": "配置格式或字段值无效"})

        def do_POST(self):
            if not self.authorized():
                return
            path = urlsplit(self.path).path
            if not path.startswith("/actions/"):
                self.reply(404, {"error": "未知接口"})
                return
            try:
                body = self.body()
                cid = body.get("command_id")
                if type(cid) not in {str, int} or not str(cid) or len(str(cid)) > 128 or not isinstance(body.get("payload", {}), dict):
                    raise ValueError()
                action_id = unquote(path[len("/actions/"):])
                result = runtime.execute(cid, action_id, body.get("payload", {}),
                                         background=action_id == "run_now", ack_on_complete=True)
                runtime.state.ack_command(cid)
                if result["state"] == "running":
                    result = {"state": "completed", "result": "已受理后台生成并推送，请稍后在推送历史查看结果"}
                self.reply(200, result)
            except (ValueError, TypeError, KeyError):
                self.reply(400, {"error": "命令格式无效"})
    return ThreadingHTTPServer((settings.server_host, settings.server_port), Handler)
