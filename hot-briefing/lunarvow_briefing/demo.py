"""Loopback HTTP fixtures exercise the real RSS, article, image and LLM clients."""
from __future__ import annotations

import io
import json
import threading
from contextlib import contextmanager
from datetime import datetime, timezone
from email.utils import format_datetime
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from PIL import Image

from .config import Config, Section, Settings, Source


@contextmanager
def demo(config: Config):
    output = io.BytesIO()
    Image.new("RGB", (1600, 900), "#283f65").save(output, "PNG")
    picture = output.getvalue()

    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *_):
            pass

        def send(self, body: bytes, content_type: str, status=200):
            self.send_response(status)
            self.send_header("Content-Type", content_type)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def do_GET(self):
            base = f"http://127.0.0.1:{self.server.server_port}"
            if self.path.startswith("/x"):
                self.send(b"rate limited", "text/plain", 429)
            elif self.path.startswith("/rss"):
                when = format_datetime(datetime.now(timezone.utc))
                body = f'''<rss version="2.0"><channel><title>Mock official</title>
                <item><title>Example Model 2.1 发布</title><link>{base}/article/model</link><pubDate>{when}</pubDate>
                <description><![CDATA[模型2.1于今日发布；上下文128K，测试集提升12%，仅面向测试项目。
                <img src="{base}/picture.png" width="1600" height="900"/>]]></description></item>
                <item><title>开发工具 4.0</title><link>{base}/article/tool</link><pubDate>{when}</pubDate>
                <description>工具4.0增加Linux ARM64支持，要求Python 3.11以上。</description></item>
                </channel></rss>'''
                self.send(body.encode(), "application/rss+xml; charset=utf-8")
            elif self.path.startswith("/api/s"):
                self.send(json.dumps({"status": "cache", "items": [
                    {"title": "媒体快讯：Example Model 2.1 发布", "url": base + "/article/media",
                     "description": "上下文128K、提升12%，测试项目可用。"}]}).encode(), "application/json")
            elif self.path.startswith("/picture"):
                self.send(picture, "image/png")
            else:
                facts = "工具4.0支持Linux ARM64，要求Python 3.11及以上。" if "tool" in self.path else "模型2.1版本上下文128K；公开测试集提升12%。本次仅向测试项目开放。"
                body = f'<html><article><h1>Example release</h1><p>{facts}</p><img src="{base}/picture.png" width="1600" height="900"/><img src="{base}/pixel.png" width="1" height="1"/></article></html>'
                self.send(body.encode(), "text/html; charset=utf-8")

        def do_POST(self):
            body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
            raw_content = body["messages"][-1]["content"]
            data = json.loads(raw_content.split("待处理资料 JSON：\n", 1)[-1])
            if data["stage"] == "cluster":
                model = [c for c in data["candidates"] if "model" in c["url"] or "media" in c["url"]]
                tools = [c for c in data["candidates"] if "tool" in c["url"]]
                clusters = []
                if model:
                    clusters.append({"section": model[0]["sections"][0], "members": [c["id"] for c in model]})
                if tools:
                    clusters.append({"section": tools[0]["sections"][0], "members": [c["id"] for c in tools]})
                result = {"clusters": clusters}
            else:
                items = []
                for event in data["events"]:
                    first = event["evidence"][0]
                    images = [image["ref"] for evidence in event["evidence"] for image in evidence["images"]]
                    detail = "工具4.0增加Linux ARM64支持，要求Python 3.11+。" if "tool" in first["url"] else "模型2.1的上下文为128K，测试集提升12%，仅面向测试项目。"
                    items.append({"cluster_id": event["cluster_id"], "title": first["title"],
                                  "lead": "演示资料：版本发布及适用范围更新。",
                                  "detail": "此为本地mock演示资料：" + detail,
                                  "urls": [e["url"] for e in event["evidence"]], "image_refs": images[:2]})
                result = {"items": items}
            content = '<think>先核对资料。</think>\n```json\n' + json.dumps(result, ensure_ascii=False) + '\n```'
            self.send(json.dumps({"choices": [{"message": {"content": content}}]}).encode(), "application/json")

    server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    base = f"http://127.0.0.1:{server.server_port}"
    names = [s.name for s in config.sections]
    official = Source("Mock官网", "rss", base + "/rss", True)
    hot = Source("Mock热榜", "newsnow", "mock")
    x = Source("Mock X（故意429）", "rss", base + "/x", is_x=True)
    if len(names) == 1:
        mock_config = Config([Section(names[0], 0, 4, sources=(official, hot, x))])
    else:
        development = next((name for name in names[1:] if "开发" in name), names[1])
        mock_config = Config([Section(names[0], 0, 4, keywords=("Model",), sources=(official, hot, x)),
                              Section(development, 1, 4, keywords=("工具",), sources=(official,))])
    try:
        yield mock_config, Settings(llm_url=base + "/v1", llm_key="mock-key", llm_model="mock", newsnow_url=base + "/api/s")
    finally:
        server.shutdown()
        server.server_close()
        thread.join()
