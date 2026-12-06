from __future__ import annotations

import base64
import copy
import json
import tempfile
import threading
import time
import unittest
from datetime import datetime
from dataclasses import replace
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from unittest.mock import patch
from urllib.parse import urlsplit

import requests

from cloud_briefing.__main__ import create_runtime
from cloud_briefing.client import LunarVow, PushError, validate_payload
from cloud_briefing.config import BJ, Candidate, Settings, normalize_values
from cloud_briefing.manifest import manifest
from cloud_briefing.pipeline import build_evidence, build_push, run, candidate_limit, EVIDENCE_CHAR_BUDGET
from cloud_briefing.runtime import Runtime, HEARTBEAT_SECONDS
from cloud_briefing.server import create_server
from cloud_briefing.sources import collect, enrich, fetch, parse_hot, parse_rss, plain, read_source, search, test_sources, SourceTimeout
from cloud_briefing.state import RETENTION, State, fingerprints, normalize_title, normalize_url


class MockServer:
    def __init__(self):
        self.requests, self.runs, self.commands, self.finished = [], {}, [], []
        self.enabled, self.version, self.values = True, 1, {}
        self.finish_status = {}
        self.lose_ack, self.fail_finish, self.fail_llm = False, False, False
        owner = self
        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *_):
                pass

            def reply(self, body, status=200, kind="application/json"):
                if not isinstance(body, bytes):
                    body = json.dumps(body, ensure_ascii=False).encode()
                self.send_response(status)
                self.send_header("Content-Type", kind)
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            def do_GET(self):
                owner.requests.append(("GET", self.path, dict(self.headers), None))
                path = urlsplit(self.path).path
                if path.endswith("/runs"):
                    if self.headers.get("Authorization") != "Bearer bot-token":
                        self.reply({}, 401)
                    else:
                        self.reply({"runs": list(owner.runs.values())})
                elif path == "/rss":
                    self.reply(f'<rss version="2.0"><channel><item><title>模型 2.1 发布</title><link>{owner.url}/article/1?utm_source=rss</link><description>支持 ARM64</description></item></channel></rss>'.encode(), kind="application/rss+xml")
                elif path == "/atom":
                    self.reply(f'<feed xmlns="http://www.w3.org/2005/Atom"><entry><title>游戏版本 4.0</title><link rel="self" href="{owner.url}/atom"/><link href="{owner.url}/article/2"/><summary>新增合作模式</summary></entry></feed>'.encode(), kind="application/atom+xml")
                elif path == "/hot":
                    self.reply({"data": {"results": [{"title": "模型 2.1 发布", "mobileUrl": owner.url + "/article/1?spm=a", "hot": 100},
                                                     {"title": "芯片新产品", "link": owner.url + "/article/3", "rank": 2}]}})
                elif path == "/search":
                    self.reply({"web": {"results": [{"title": "搜索资料", "url": owner.url + "/article/4", "description": "事实"}]}})
                elif path == "/oversize":
                    self.reply(b"x" * ((2 << 20) + 1))
                elif path.startswith("/article"):
                    self.reply(('<article><h1>模型与游戏</h1><p>新版本支持ARM64，多人合作。</p><script>secret script</script>' + 'x' * (300 << 10) + '</article>').encode(), kind="text/html")
                else:
                    self.reply({}, 500)

            def do_POST(self):
                body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
                owner.requests.append(("POST", self.path, dict(self.headers), body))
                path = urlsplit(self.path).path
                if path.endswith("/chat/completions"):
                    if owner.fail_llm:
                        self.reply({}, 503)
                        return
                    raw_content = body["messages"][-1]["content"]
                    data = json.loads(raw_content.split("待处理资料 JSON：\n", 1)[-1])
                    evidence = data["evidence"]
                    items = [{"members": [c["id"]], "section": "AI 进展", "title": c["title"], "lead": "远程模型生成的中文导语", "detail": "版本2.1支持ARM64，资料有明确说明。", "urls": ["https://invented.invalid"]} for c in evidence]
                    self.reply({"choices": [{"message": {"content": '<think>资料核对</think>```json\n' + json.dumps({"items": items}, ensure_ascii=False) + '\n```'}}]})
                    return
                if self.headers.get("Authorization") != "Bearer bot-token":
                    self.reply({}, 401)
                    return
                if path.endswith(("/register", "/heartbeat")):
                    self.reply({"plugin_id": "cloud-briefing", "enabled": owner.enabled, "config_version": owner.version,
                                "config_values": owner.values, "pending_commands": owner.commands})
                elif path.endswith("/finish"):
                    owner.finished.append((path, body))
                    self.reply({}, owner.finish_status.get(path.split("/")[-2], 503 if owner.fail_finish else 200))
                elif path.endswith("/push"):
                    if not owner.enabled:
                        self.reply({}, 409)
                        return
                    key = body["idempotency_key"]
                    duplicate = key in owner.runs
                    if not duplicate:
                        owner.runs[key] = {"id": len(owner.runs)+1, "state": "sending", "created_at": datetime.now(BJ).isoformat(), "delivery_report": [], "summary_json": body["summary_json"]}
                    run = owner.runs[key]
                    if owner.lose_ack and not duplicate:
                        self.reply({}, 503)
                    else:
                        self.reply({"run_id": run["id"], "state": run["state"], "duplicate": duplicate, "delivery_report": run["delivery_report"]})
                else:
                    self.reply({}, 404)
        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.url = f"http://127.0.0.1:{self.server.server_port}"
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()

    def close(self):
        self.server.shutdown()
        self.server.server_close()
        self.thread.join()


class CloudTests(unittest.TestCase):
    def setUp(self):
        self.mock = MockServer()
        self.addCleanup(self.mock.close)
        self.settings = Settings(cloud_url=self.mock.url + "/bot?tenant=demo", plugin_token="bot-token", llm_url=self.mock.url+"/v1", llm_key="llm-token", llm_model="mock", server_host="127.0.0.1", server_port=0, server_token="server-token")
        self.state = State(":memory:")
        self.addCleanup(self.state.close)
        self.runtime = create_runtime(self.settings, self.state)
        self.addCleanup(self.runtime.client.close)
        self.addCleanup(self.runtime.close)
        self.values = {k: copy.deepcopy(v["default"]) for k,v in manifest(self.settings)["config_schema"].items()}
        self.values["sources"] = [{"name": name, "kind": kind, "url": self.mock.url+url, "topic_hint": "AI 进展", "enabled": True}
                                   for name,kind,url in [("RSS", "rss", "/rss"), ("Atom", "rss", "/atom"), ("热榜", "hot_json", "/hot")]]
        self.mock.values = self.values
        self.runtime.apply(self.runtime.client.register(self.runtime.manifest))

    def join_jobs(self):
        for worker in self.runtime.workers:
            worker.join(10)
            self.assertFalse(worker.is_alive())
        self.runtime.flush()

    def test_rss_atom_and_hot_parse_all_link_variants(self):
        rows = collect(self.values, self.settings)
        self.assertEqual(len(rows), 4)
        self.assertIn("支持 ARM64", rows[0].snippet)
        self.assertTrue(any(c.url.endswith("/article/2") for c in rows))
        self.assertTrue(any("100" in c.snippet for c in rows))
        for key in ("data", "items", "results"):
            for link in ("url", "mobileUrl", "link"):
                raw = json.dumps({key: [{"title": "热点", link: "https://example.org/a", "rank": 1}]})
                self.assertEqual(len(parse_hot(raw, {"name": "源"})), 1)

    def test_feed_limit_and_article_prefix_limit_and_plain_text(self):
        with self.assertRaises(Exception):
            fetch(self.mock.url+"/oversize")
        raw = fetch(self.mock.url+"/article/1", limit=256 << 10, prefix=True)
        self.assertEqual(len(raw), 256 << 10)
        c = enrich(Candidate("新闻", self.mock.url+"/article/1", "源"), self.settings)
        self.assertIn("ARM64", c.body)
        self.assertNotIn("secret script", c.body)
        self.assertLessEqual(len(c.body), 1200)
        with patch("cloud_briefing.sources.fetch", return_value=b'<rss/>') as get:
            read_source(self.values["sources"][0], self.settings)
            self.assertEqual(get.call_args.args[0], self.mock.url+"/rss")
        self.assertEqual(fetch.__kwdefaults__["timeout"], 8)
        self.assertEqual(fetch.__kwdefaults__["limit"], 2 << 20)

    def test_xml_entities_are_rejected_and_broken_source_isolated(self):
        malicious = b'<!DOCTYPE rss [<!ENTITY x "expanded">]><rss><channel><item><title>&x;</title></item></channel></rss>'
        with self.assertRaises(Exception):
            parse_rss(malicious, {"name": "源"})
        values = copy.deepcopy(self.values)
        values["sources"].append({"name": "坏源", "kind": "rss", "url": self.mock.url+"/bad", "enabled": True, "topic_hint": ""})
        self.assertEqual(len(collect(values, self.settings)), 4)

    def test_brave_and_openserp_search_headers_and_results(self):
        self.settings.search_url = self.mock.url+"/search?region=cn"
        self.settings.search_key = "search-token"
        self.assertEqual(len(search("AI 进展", self.settings)), 1)
        last = self.mock.requests[-1]
        self.assertIn("region=cn", last[1])
        self.assertEqual(last[2]["X-Subscription-Token"], "search-token")
        self.settings.search_provider = "openserp"
        self.assertEqual(len(search("游戏", self.settings)), 1)
        self.assertEqual(self.mock.requests[-1][2]["Authorization"], "Bearer search-token")

    def test_schema_types_defaults_actions_and_model_override(self):
        schema = self.runtime.manifest["config_schema"]
        self.assertEqual(schema["topics"]["item_type"], "string")
        self.assertEqual(schema["sources"]["items"]["kind"]["options"], ["rss", "hot_json"])
        self.assertEqual(schema["max_items"]["max"], 30)
        self.assertEqual([a["id"] for a in self.runtime.manifest["actions"]], ["run_now", "test_sources"])
        values = copy.deepcopy(self.values) | {"llm_model": "panel-model", "fetch_article": False, "max_items": 3}
        result = run(values, self.settings, self.state)
        self.assertEqual(result["item_count"], 3)
        llm = [r for r in self.mock.requests if r[1].endswith("chat/completions")][-1]
        self.assertEqual(llm[3]["model"], "panel-model")
        self.assertFalse(any(urlsplit(r[1]).path.startswith("/article") for r in self.mock.requests))
        self.assertNotIn("invented.invalid", json.dumps(result))

    def test_full_run_accepted_then_confirmed_then_72h_expiry(self):
        result = run(self.values, self.settings, self.state)
        self.assertEqual(result["item_count"], 3)
        self.assertTrue(self.state.pending())
        c = Candidate("模型 2.1 发布", self.mock.url+"/article/1?ref=x&gclid=a", "源")
        self.assertEqual(len(self.state.unseen([c])), 1)
        receipt = next(iter(self.mock.runs.values()))
        receipt["state"], receipt["delivery_report"] = "partial", [{"state": "partial"}]
        self.runtime.client.reconcile(self.state)
        self.assertEqual(len(self.state.unseen([c])), 1)
        receipt["delivery_report"] = [{"state": "confirmed"}]
        self.runtime.client.reconcile(self.state)
        self.assertEqual(self.state.unseen([c]), [])
        self.assertEqual(self.state.unseen([Candidate(c.title, "https://other.org/story", "另一源")]), [])
        self.state.db.execute("UPDATE seen SET sent_at=?", (time.time()-RETENTION-1,))
        self.state.db.commit()
        self.assertEqual(len(self.state.unseen([c])), 1)
        self.assertNotIn("base64://", json.dumps(result["summary_json"]))

    def test_push_retries_same_body_and_reconciles_lost_ack(self):
        self.mock.lose_ack = True
        result = run(self.values, self.settings, self.state)
        self.assertTrue(result["_receipt"]["duplicate"])
        bodies = [r[3] for r in self.mock.requests if urlsplit(r[1]).path.endswith("/push")]
        self.assertEqual(bodies[0], bodies[1])
        self.assertTrue(self.state.pending())
        self.assertTrue(self.runtime.client.matches_archive(result["_receipt"]["run_id"], result))

    def test_failed_receipt_and_model_failure_do_not_mark_sent(self):
        result = run(self.values, self.settings, self.state)
        next(iter(self.mock.runs.values()))["state"] = "failed"
        self.runtime.client.reconcile(self.state)
        self.assertFalse(self.state.pending())
        self.mock.fail_llm = True
        with self.assertRaises(PushError):
            run(self.values, self.settings, self.state)
        self.assertEqual(len(self.mock.runs), 1)

    def test_pull_commands_finish_and_duplicate_idempotency(self):
        for cid, action in [(1, "run_now"), (2, "test_sources")]:
            self.mock.commands = [{"id": cid, "action_id": action, "payload": {}}]
            self.runtime.heartbeat_once()
            self.join_jobs()
            self.runtime.heartbeat_once()
            self.join_jobs()
        self.assertEqual(len(self.mock.runs), 1)
        self.assertIn("run_id=1", self.mock.finished[0][1]["result"])
        self.assertIn("检测完成", self.mock.finished[-1][1]["result"])
        self.assertTrue(all(r[1]["state"] == "completed" for r in self.mock.finished))
        for method,path,headers,body in self.mock.requests:
            if "/api/plugins/v1/" in path:
                self.assertEqual(headers["Authorization"], "Bearer bot-token")
                self.assertTrue(path.startswith("/bot/"))
                self.assertIn("tenant=demo", path)
                self.assertNotIn("X-CSRF-Token", headers)

    def test_disabled_heartbeat_and_schedule_skip_and_reenable(self):
        self.mock.enabled = False
        self.mock.commands = [{"id": "disabled", "action_id": "run_now", "payload": {}}]
        self.runtime.heartbeat_once()
        self.runtime.scheduled_tick(self.runtime.due)
        self.join_jobs()
        self.assertFalse(self.mock.runs)
        self.assertEqual(self.mock.finished[-1][1]["state"], "failed")
        self.mock.enabled = True
        self.runtime.heartbeat_once()
        self.assertTrue(self.runtime.enabled)
        self.assertEqual(HEARTBEAT_SECONDS, 30)

    def test_heartbeat_hot_update_and_stale_config_rejected(self):
        self.mock.version = 2
        self.mock.values = self.values | {"schedule_times": ["04:01", "16:02"], "topics": ["芯片"], "max_items": 3}
        self.runtime.heartbeat_once()
        self.assertEqual(self.runtime.snapshot()["topics"], ["芯片"])
        self.assertIn(self.runtime.due.strftime("%H:%M"), ["04:01", "16:02"])
        self.runtime.apply({"enabled": False, "config_version": 1, "config_values": self.values})
        self.assertTrue(self.runtime.enabled)
        self.assertEqual(self.state.remote_config()["config_version"], 2)

    def test_config_validation_strict_times_and_types(self):
        for values in ({"schedule_times": ["8:30"]}, {"schedule_times": ["24:00"]}, {"max_items": True}, {"sources": [{}]}, {"fetch_article": "true"}):
            with self.assertRaises(ValueError):
                normalize_values(self.values | values)

    def test_persisted_config_command_results_and_interrupted_command(self):
        with tempfile.TemporaryDirectory() as directory:
            file = Path(directory)/"cloud.sqlite3"
            state = State(file)
            state.save_config(5, False, self.values | {"topics": ["游戏"]})
            state.claim_command("complete")
            state.complete_command("complete", "completed", "已推送")
            state.claim_command("running")
            state.close()
            state = State(file)
            runtime = create_runtime(self.settings, state)
            try:
                self.assertFalse(runtime.enabled)
                self.assertEqual(runtime.snapshot()["topics"], ["游戏"])
                self.assertEqual(runtime.execute("complete", "run_now")["result"], "已推送")
                self.assertEqual(runtime.execute("running", "run_now")["state"], "failed")
            finally:
                runtime.close()
                runtime.client.close()
                state.close()

    def test_http_manifest_config_action_and_bearer_auth(self):
        server = create_server(self.runtime, self.settings)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        url = f"http://127.0.0.1:{server.server_port}"
        headers = {"Authorization": "Bearer server-token"}
        try:
            self.assertEqual(requests.get(url+"/manifest", timeout=5).status_code, 401)
            response = requests.get(url+"/manifest", headers=headers, timeout=5)
            self.assertEqual(response.json(), self.runtime.manifest)
            response = requests.put(url+"/config", headers=headers, json={"enabled": True, "config_version": 9, "config_values": self.values | {"topics": ["新主题"], "fetch_article": False}}, timeout=5)
            self.assertEqual(response.status_code, 200)
            self.assertEqual(self.runtime.snapshot()["topics"], ["新主题"])
            for _ in range(2):
                response = requests.post(url+"/actions/run_now", headers=headers, json={"command_id": "http-1", "payload": {}}, timeout=10)
                self.assertEqual(response.json()["state"], "completed")
                self.assertTrue("已受理后台" in response.json()["result"] or "run_id=1" in response.json()["result"])
            self.join_jobs()
            self.assertIn("run_id=1", self.state.command("http-1")["result"])
            self.assertEqual(len(self.mock.runs), 1)
            response = requests.post(url+"/actions/test_sources", headers=headers, json={"command_id": "http-2", "payload": {}}, timeout=10)
            self.assertIn("检测完成", response.json()["result"])
            response = requests.put(url+"/config", headers=headers, json={"enabled": True, "config_version": 10, "config_values": {"max_items": 31}}, timeout=5)
            self.assertEqual(response.status_code, 400)
            self.assertEqual(response.json()["error"], "单次条数须为3～30")
            self.assertEqual(self.runtime.version, 9)
            response = requests.post(url+"/actions/run_now", headers=headers, json={"payload": {}}, timeout=5)
            self.assertEqual(response.status_code, 400)
        finally:
            server.shutdown()
            server.server_close()
            thread.join()

    def test_http_action_does_not_block_config_or_reentrant_rejection(self):
        started, release = threading.Event(), threading.Event()
        def slow(*args):
            started.set()
            release.wait(5)
            return "完成"
        self.runtime.action = slow
        self.runtime.execute("slow", "run_now", background=True)
        self.assertTrue(started.wait(1))
        try:
            self.assertEqual(self.runtime.execute("busy", "run_now")["result"], "当前已有简报任务正在运行")
            self.mock.version = 2
            self.mock.enabled = False
            self.runtime.heartbeat_once()
            self.assertFalse(self.runtime.enabled)
        finally:
            release.set()
        self.join_jobs()

    def test_finish_failure_uses_outbox_without_reexecuting(self):
        self.mock.commands = [{"id": "retry", "action_id": "test_sources", "payload": {}}]
        self.mock.fail_finish = True
        self.runtime.heartbeat_once()
        self.join_jobs()
        source_count = sum(r[0]=="GET" and urlsplit(r[1]).path in {"/rss", "/atom", "/hot"} for r in self.mock.requests)
        self.assertTrue(self.state.command_outbox())
        self.mock.fail_finish = False
        self.runtime.heartbeat_once()
        self.join_jobs()
        self.assertEqual(sum(r[0]=="GET" and urlsplit(r[1]).path in {"/rss", "/atom", "/hot"} for r in self.mock.requests), source_count)
        self.assertFalse(self.state.command_outbox())

    def test_payload_validation_and_daily_slots(self):
        sections = [{"name": "要闻", "items": [{"title": "标题", "lead": "导语", "detail": "详情", "source": "源", "urls": ["https://example.org"]}]}]
        now = datetime(2026,12,5,8,30,tzinfo=BJ)
        p = build_push(sections, self.settings, now, True, "08:30")
        self.assertEqual(p["idempotency_key"], "cloud-briefing:2026-12-05:08:30")
        self.assertNotEqual(p["idempotency_key"], build_push(sections, self.settings, now, True, "21:15")["idempotency_key"])
        self.assertIn("manual:", build_push(sections, self.settings, now)["idempotency_key"])
        for mutation in [lambda x: x["summary_json"].update(title="base64://abc"),
                         lambda x: x["summary_json"].update(title="data:image/png;base64,abc"),
                         lambda x: x["nodes"][0].update(images=["https://example.org/i"]*16),
                         lambda x: x["nodes"][0].update(images=["base64://"+base64.b64encode(b'x'*((2<<20)+1)).decode()]),
                         lambda x: x.update(fallback_text="x"*(16<<20))]:
            value = copy.deepcopy(p)
            mutation(value)
            with self.assertRaises(PushError):
                validate_payload(value)

    def test_scheduled_tick_uses_due_date_clock_and_runs_once(self):
        due = self.runtime.due
        self.runtime.scheduled_tick(due)
        self.join_jobs()
        self.runtime.scheduled_tick(due)
        bodies = [r[3] for r in self.mock.requests if urlsplit(r[1]).path.endswith("/push")]
        self.assertEqual(len(bodies), 1)
        self.assertEqual(bodies[0]["idempotency_key"], f"cloud-briefing:{due.date()}:{due.strftime('%H:%M')}")
        self.assertEqual(bodies[0]["trigger_kind"], "scheduled")

    def test_disable_between_summary_and_push_prevents_delivery(self):
        original = __import__("cloud_briefing.pipeline", fromlist=["summarize"]).summarize
        def summarize_then_disable(*args):
            result = original(*args)
            self.runtime.apply({"enabled": False, "config_version": 1, "config_values": self.values})
            return result
        with patch("cloud_briefing.pipeline.summarize", side_effect=summarize_then_disable):
            self.assertIsNone(run(self.values, self.settings, self.state, can_push=self.runtime.is_enabled))
        self.assertFalse(self.mock.runs)

    def test_action_exception_result_and_log_hide_credentials(self):
        def broken(*_):
            raise RuntimeError("secret-auth-token")
        self.runtime.action = broken
        with self.assertLogs("cloud_briefing.runtime", level="ERROR") as logs:
            result = self.runtime.execute("bad", "run_now")
        self.assertEqual(result["state"], "failed")
        self.assertNotIn("secret-auth-token", str(logs.output) + result["result"])

    def test_unauthenticated_http_mode_when_token_is_empty(self):
        self.settings.server_token = ""
        server = create_server(self.runtime, self.settings)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            url = f"http://127.0.0.1:{server.server_port}"
            self.assertEqual(requests.get(url+"/manifest", timeout=5).status_code, 200)
        finally:
            server.shutdown()
            server.server_close()
            thread.join()

    def test_http_synchronous_action_allows_live_config_and_busy_response(self):
        started, release = threading.Event(), threading.Event()
        def slow(*_):
            started.set()
            release.wait(5)
            return "完成"
        self.runtime.action = slow
        server = create_server(self.runtime, self.settings)
        service = threading.Thread(target=server.serve_forever, daemon=True)
        service.start()
        url = f"http://127.0.0.1:{server.server_port}"
        headers = {"Authorization": "Bearer server-token"}
        results = []
        job = threading.Thread(target=lambda: results.append(requests.post(url+"/actions/run_now", headers=headers, json={"command_id": "sync", "payload": {}}, timeout=10).json()))
        job.start()
        try:
            self.assertTrue(started.wait(2))
            response = requests.put(url+"/config", headers=headers, json={"enabled": True, "config_version": 12, "config_values": self.values | {"topics": ["在线更新"]}}, timeout=2)
            self.assertEqual(response.status_code, 200)
            self.assertEqual(self.runtime.snapshot()["topics"], ["在线更新"])
            response = requests.post(url+"/actions/run_now", headers=headers, json={"command_id": "sync-busy", "payload": {}}, timeout=2)
            self.assertEqual(response.json()["result"], "当前已有简报任务正在运行")
        finally:
            release.set()
            job.join(5)
            server.shutdown()
            server.server_close()
            service.join()
        self.join_jobs()
        self.assertEqual(results[0]["state"], "completed")
        self.assertIn("已受理后台", results[0]["result"])

    def test_http_bootstrap_without_outbound_token_serves_control_and_sources(self):
        settings = replace(self.settings, mode="http", cloud_url="", plugin_token="")
        state = State(":memory:")
        runtime = create_runtime(settings, state)
        self.assertIsNone(runtime.client)
        server = create_server(runtime, settings)
        service = threading.Thread(target=server.serve_forever, daemon=True)
        service.start()
        control = threading.Thread(target=runtime.serve)
        url = f"http://127.0.0.1:{server.server_port}"
        headers = {"Authorization": "Bearer server-token"}
        try:
            with self.assertLogs("cloud_briefing.runtime", level="INFO") as logs:
                control.start()
                response = requests.get(url+"/manifest", headers=headers, timeout=2)
                self.assertEqual(response.status_code, 200)
                response = requests.put(url+"/config", headers=headers, json={"enabled": True, "config_version": 1, "config_values": self.values}, timeout=2)
                self.assertEqual(response.status_code, 200)
                response = requests.post(url+"/actions/test_sources", headers=headers, json={"command_id": "bootstrap-test", "payload": {}}, timeout=3)
                self.assertEqual(response.json()["state"], "completed")
                self.assertIn("检测完成", response.json()["result"])
                response = requests.post(url+"/actions/run_now", headers=headers, json={"command_id": "bootstrap-run", "payload": {}}, timeout=2)
                self.assertEqual(response.json(), {"state": "failed", "result": "尚未配置 LUNARVOW_PLUGIN_TOKEN，无法向 LunarVow 推送"})
                runtime.heartbeat_once()
                runtime.scheduled_tick(runtime.due)
                runtime.flush()
                self.assertTrue(control.is_alive())
                self.assertFalse(state.command_outbox())
                runtime.stop.set()
                control.join(2)
            self.assertIn("HTTP 控制面已就绪；尚未配置 LUNARVOW_PLUGIN_TOKEN", str(logs.output))
            self.assertFalse(self.mock.runs)
        finally:
            runtime.stop.set()
            if control.ident:
                control.join(2)
            server.shutdown()
            server.server_close()
            service.join()
            runtime.close()
            state.close()

    def test_pull_requires_all_outbound_settings(self):
        for field in ("cloud_url", "plugin_id", "plugin_token"):
            with self.subTest(field=field):
                settings = replace(self.settings, mode="pull", **{field: ""})
                with self.assertRaises(PushError):
                    create_runtime(settings, self.state)

    def test_http_run_returns_immediately_and_never_sends_pull_finish(self):
        import cloud_briefing.__main__ as entry
        original = entry.run
        started, release = threading.Event(), threading.Event()
        calls = []
        def delayed(*args, **kwargs):
            calls.append(1)
            started.set()
            release.wait(5)
            return original(*args, **kwargs)
        server = create_server(self.runtime, self.settings)
        service = threading.Thread(target=server.serve_forever, daemon=True)
        service.start()
        url = f"http://127.0.0.1:{server.server_port}"
        headers = {"Authorization": "Bearer server-token"}
        try:
            with patch.object(entry, "run", side_effect=delayed):
                begin = time.monotonic()
                response = requests.post(url+"/actions/run_now", headers=headers, json={"command_id": "async", "payload": {}}, timeout=2)
                self.assertLess(time.monotonic() - begin, 1.5)
                self.assertEqual(response.json(), {"state": "completed", "result": "已受理后台生成并推送，请稍后在推送历史查看结果"})
                self.assertTrue(started.wait(1))
                duplicate = requests.post(url+"/actions/run_now", headers=headers, json={"command_id": "async", "payload": {}}, timeout=2)
                self.assertEqual(duplicate.json()["state"], "completed")
                busy = requests.post(url+"/actions/run_now", headers=headers, json={"command_id": "async-busy", "payload": {}}, timeout=2)
                self.assertEqual(busy.json()["result"], "当前已有简报任务正在运行")
                self.runtime.flush()
                release.set()
                self.join_jobs()
            self.assertEqual(calls, [1])
            self.assertEqual(len(self.mock.runs), 1)
            self.assertIn("run_id=1", self.state.command("async")["result"])
            self.assertFalse(self.state.command_outbox())
            self.assertFalse(self.mock.finished)
            duplicate = requests.post(url+"/actions/run_now", headers=headers, json={"command_id": "async", "payload": {}}, timeout=2)
            self.assertIn("run_id=1", duplicate.json()["result"])
            self.assertEqual(calls, [1])
        finally:
            release.set()
            self.runtime.close()
            server.shutdown()
            server.server_close()
            service.join()

    def test_http_ack_ownership_survives_completion_and_restart_with_old_schema(self):
        import sqlite3
        with tempfile.TemporaryDirectory() as directory:
            file = Path(directory)/"legacy.sqlite3"
            with sqlite3.connect(file) as db:
                db.execute("CREATE TABLE commands(id TEXT PRIMARY KEY, state TEXT, result TEXT, acknowledged INTEGER DEFAULT 0)")
                db.execute("INSERT INTO commands VALUES('old','completed','旧命令',0)")
            db.close()
            state = State(file)
            self.assertTrue(state.claim_command("http-done", ack_on_complete=True))
            state.complete_command("http-done", "completed", "完成")
            self.assertTrue(state.claim_command("http-interrupted", ack_on_complete=True))
            self.assertEqual([r[0] for r in state.command_outbox()], ["old"])
            state.close()
            state = State(file)
            try:
                self.assertEqual(state.command("http-interrupted")["state"], "failed")
                state.complete_command("http-done", "completed", "完成")
                self.assertEqual([r[0] for r in state.command_outbox()], ["old"])
            finally:
                state.close()

    def test_source_detection_global_deadline_reports_all_sources_and_caps_concurrency(self):
        release = threading.Event()
        guard = threading.Lock()
        active = maximum = 0
        def probe(source, settings, **kwargs):
            nonlocal active, maximum
            if source["name"] == "fast":
                return [], "0 条"
            with guard:
                active += 1
                maximum = max(maximum, active)
            try:
                release.wait(2)
                return [], "0 条"
            finally:
                with guard:
                    active -= 1
        values = self.values | {"sources": [self.values["sources"][0] | {"name": name} for name in ["fast", *[f"slow-{i}" for i in range(20)]]]}
        try:
            with patch("cloud_briefing.sources.SOURCE_TEST_BUDGET", .15), patch("cloud_briefing.sources.read_source", side_effect=probe):
                begin = time.monotonic()
                result = test_sources(values, self.settings)
                self.assertLess(time.monotonic() - begin, 1)
                self.assertIn("fast：0 条", result)
                self.assertIn("slow-19：超时", result)
                self.assertEqual(result.count("超时"), 20)
                self.assertLessEqual(maximum, 4)
        finally:
            release.set()
        with patch("cloud_briefing.sources.fetch", side_effect=SourceTimeout("超时")):
            self.assertEqual(read_source(self.values["sources"][0], self.settings)[1], "超时")

    def test_many_long_articles_bound_candidate_count_and_serialized_evidence(self):
        for max_items in (3, 10, 20, 30):
            with self.subTest(max_items=max_items):
                candidates = [Candidate(f"长文章{i}", f"https://example.org/{i}", f"信源{i%4}", snippet="摘录"*2000, body="正文"*4000) for i in range(80)]
                values = self.values | {"max_items": max_items}
                with patch("cloud_briefing.pipeline.collect", return_value=candidates), patch("cloud_briefing.pipeline.enrich", side_effect=lambda c, _: c) as get:
                    self.assertIsNotNone(run(values, self.settings, self.state))
                self.assertEqual(get.call_count, min(36, max(24, max_items*2)))
                requests_ = [r for r in self.mock.requests if urlsplit(r[1]).path.endswith("chat/completions")]
                evidence = json.loads(requests_[-1][3]["messages"][-1]["content"])["evidence"]
                self.assertLessEqual(len(evidence), candidate_limit(values))
                self.assertLessEqual(len(json.dumps(evidence, ensure_ascii=False)), EVIDENCE_CHAR_BUDGET)
                self.assertTrue(all(len(row["text"]) <= 800 for row in evidence))
                self.assertEqual(evidence[0]["source"], "信源0")
                self.assertEqual(evidence[1]["source"], "信源1")

    def test_evidence_metadata_and_fallback_also_respect_total_budget(self):
        candidates = [Candidate("长标题"*150, f"https://example.org/{i}", "媒体", snippet="短摘录"*100, body="正文"*4000, id=f"c{i}") for i in range(80)]
        evidence = build_evidence(candidates, self.values | {"max_items": 30})
        self.assertLessEqual(len(json.dumps(evidence, ensure_ascii=False)), 28_000)
        self.assertLessEqual(len(evidence), 36)
        self.assertLess(len(evidence), 36)
        first = Candidate("标题", "https://example.org/", "媒体", body="正文"*400, id="c1")
        size = len(json.dumps(build_evidence([first], self.values)[0], ensure_ascii=False))
        first.url += "x" * (EVIDENCE_CHAR_BUDGET - 4 - 500 - size)
        second = Candidate("标题2", "https://example.org/2", "媒体", snippet="摘录"*100, body="正文"*400, id="c2")
        fallback = build_evidence([first, second], self.values)
        self.assertEqual(len(fallback), 2)
        self.assertLessEqual(len(fallback[1]["text"]), 160)
        self.assertLessEqual(len(json.dumps(fallback, ensure_ascii=False)), 28_000)
        candidates[0].url = "https://example.org/" + "x"*30_000
        self.assertEqual(build_evidence(candidates, self.values), [])

    def test_invalid_panel_config_does_not_lose_pull_commands_or_enabled(self):
        old = self.runtime.snapshot()
        for i, invalid in enumerate(({"schedule_times": ["01:00"]*4}, {"schedule_times": []}, {"sources": [{"url": ""}]}, {"max_items": "secret-config-value"}, [])):
            self.mock.version = i+2
            self.mock.values = invalid
            self.mock.commands = [{"id": f"invalid-{i}", "action_id": "test_sources", "payload": {}}]
            with self.assertLogs("cloud_briefing.runtime", level="WARNING") as logs:
                self.runtime.heartbeat_once()
            self.join_jobs()
            self.assertEqual(self.runtime.snapshot(), old)
            self.assertEqual(self.state.remote_config()["config_values"], old)
            self.assertEqual(self.mock.finished[-1][1]["state"], "completed")
            self.assertIn("保留上一份有效配置", str(logs.output))
            self.assertNotIn("secret-config-value", str(logs.output))
        self.mock.enabled = False
        self.mock.commands = [{"id": "invalid-off", "action_id": "test_sources", "payload": {}}]
        with self.assertLogs("cloud_briefing.runtime", level="WARNING"):
            self.runtime.heartbeat_once()
        self.assertFalse(self.runtime.enabled)
        self.assertFalse(self.state.remote_config()["enabled"])
        self.assertEqual(self.mock.finished[-1][1]["state"], "failed")

    def test_null_config_preserves_custom_snapshot_and_command(self):
        self.mock.version = 2
        self.mock.values = self.values | {"topics": ["自定义主题"]}
        self.runtime.heartbeat_once()
        old = self.runtime.snapshot()
        self.mock.version = 3
        self.mock.values = None
        self.mock.commands = [{"id": "null", "action_id": "test_sources", "payload": {}}]
        self.runtime.heartbeat_once()
        self.join_jobs()
        self.assertEqual(self.runtime.snapshot(), old)
        self.assertEqual(self.mock.finished[-1][1]["state"], "completed")

    def test_first_register_invalid_values_does_not_stop_command_consumption(self):
        self.mock.version = 9
        self.mock.values = {"schedule_times": []}
        self.mock.commands = [{"id": "first-invalid", "action_id": "test_sources", "payload": {}}]
        original = self.runtime.action
        def action(*args):
            result = original(*args)
            self.runtime.stop.set()
            return result
        self.runtime.action = action
        with self.assertLogs("cloud_briefing.runtime", level="WARNING"):
            self.runtime.serve()
        self.runtime.flush()
        self.assertEqual(self.state.command("first-invalid")["state"], "completed")

    def test_finish_terminal_4xx_skips_old_head_then_delivers_new_result(self):
        for status in (400, 404):
            old, new = f"old-{status}", f"new-{status}"
            for cid in (old, new):
                self.state.claim_command(cid)
                self.state.complete_command(cid, "completed", "完成")
            self.mock.finish_status[old] = status
            with self.assertLogs("cloud_briefing.runtime", level="WARNING"):
                self.runtime.flush()
            self.assertFalse(self.state.command_outbox())
            self.assertTrue(self.mock.finished[-1][0].endswith(f"/{new}/finish"))

    def test_finish_nonterminal_status_retains_outbox_and_throttles_30s(self):
        for status in (401, 429, 503):
            cid = f"retry-{status}"
            self.state.claim_command(cid)
            self.state.complete_command(cid, "completed", "完成")
            self.mock.finish_status[cid] = status
            self.runtime.retry_finish_at = 0
            with self.assertLogs("cloud_briefing.runtime", level="WARNING"):
                self.runtime.flush()
            self.assertTrue(self.state.command_outbox())
            self.assertGreater(self.runtime.retry_finish_at, time.monotonic()+28)
            count = len(self.mock.finished)
            self.runtime.flush()
            self.assertEqual(len(self.mock.finished), count)
            self.mock.finish_status[cid] = 200
            self.runtime.retry_finish_at = 0
            self.runtime.flush()
            self.assertFalse(self.state.command_outbox())

    def test_main_starts_http_before_outbound_token_and_closes_cleanly(self):
        import cloud_briefing.__main__ as entry
        settings = replace(self.settings, mode="http", cloud_url="", plugin_token="")
        state = State(":memory:")
        servers = []
        def start(runtime, config):
            server = create_server(runtime, config)
            servers.append(server)
            return server
        def serve(runtime):
            self.assertIsNone(runtime.client)
            url = f"http://127.0.0.1:{servers[0].server_port}"
            response = requests.get(url+"/manifest", headers={"Authorization": "Bearer server-token"}, timeout=2)
            self.assertEqual(response.status_code, 200)
        with patch.object(entry.Settings, "from_env", return_value=settings), patch.object(entry, "load_dotenv"), patch.object(entry, "State", return_value=state), patch.object(entry, "create_server", side_effect=start), patch.object(entry.Runtime, "serve", autospec=True, side_effect=serve), patch.object(entry.signal, "signal"):
            self.assertEqual(entry.main(), 0)
        self.assertEqual(servers[0].socket.fileno(), -1)


if __name__ == "__main__":
    unittest.main()
