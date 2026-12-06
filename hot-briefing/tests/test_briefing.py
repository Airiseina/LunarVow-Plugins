from __future__ import annotations

import base64
import io
import json
import tempfile
import threading
import time
import unittest
from datetime import datetime, timedelta
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from unittest.mock import patch

from PIL import Image

from lunarvow_briefing.__main__ import next_run, schedule_times
from lunarvow_briefing.client import LunarVow, PluginDisabled, PushError
from lunarvow_briefing.config import BJ, Candidate, Config, Section, Settings, Source, load_config, default_values, merge_config, normalize_values
from lunarvow_briefing.manifest import manifest as make_manifest
from lunarvow_briefing.runtime import Runtime, HEARTBEAT_SECONDS
from lunarvow_briefing.client import validate_payload
from lunarvow_briefing.demo import demo
from lunarvow_briefing.images import MAX_BYTES, attach_images, compress
from lunarvow_briefing.llm import Cluster, balanced_candidates, parse_json, summarize
from lunarvow_briefing.net import Fetcher, NetworkError, endpoint
from lunarvow_briefing.pipeline import build_push, run
from lunarvow_briefing.sources import Collector, html_images
from lunarvow_briefing.state import RETENTION, State, fingerprints, normalize_title, normalize_url


ROOT = Path(__file__).resolve().parent.parent


class ConfigStateTests(unittest.TestCase):
    def test_template_and_environment(self):
        config = load_config(ROOT / "config/sections.yaml", {"X_AI_LIST_ID": "12345", "RSSHUB_BASE_URL": "http://rsshub:1200"})
        self.assertEqual(len(config.sections), 6)
        self.assertEqual(config.sections[0].name, "要闻")
        x = [s for section in config.sections for s in section.sources if s.is_x]
        self.assertEqual(len(x), 1)
        self.assertEqual(x[0].address, "http://rsshub:1200/twitter/list/12345")

    def test_custom_sections_and_explicit_keyword_rules(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "sections.yaml"
            path.write_text('sections:\n- name: 我的板块\n  priority: 1\n  max_items: 2\n  keywords: ["+AI", "!广告", 模型, 产品]\n  sources:\n  - {kind: newsnow, platform: zhihu}\n', encoding="utf-8")
            config = load_config(path, {})
        section = config.sections[0]
        self.assertEqual(section.max_items, 2)
        self.assertTrue(section.matches("新AI模型发布"))
        self.assertTrue(section.matches("AI产品v1.2"))
        self.assertFalse(section.matches("产品发布"))
        self.assertFalse(section.matches("AI模型广告"))

    def test_normalization_preserves_versions_and_meaningful_queries(self):
        self.assertEqual(normalize_url("https://Example.org/a/?utm_source=x&id=2#top"), normalize_url("http://example.org/a?id=2"))
        self.assertNotEqual(normalize_url("https://example.org/a?id=2"), normalize_url("https://example.org/a?id=3"))
        self.assertEqual(normalize_title(" ＡＩ  模型发布！ "), normalize_title("ai 模型发布"))
        self.assertNotEqual(normalize_title("模型v1.2"), normalize_title("模型v12"))

    def test_dedup_requires_delivery_and_expires_after_72_hours(self):
        state = State(":memory:")
        self.addCleanup(state.close)
        first = Candidate("模型v1.2", "https://example.org/a?utm_source=x", "媒体", hints=["要闻"])
        alias = Candidate("不同标题", "https://example.org/a", "官网", first_party=True, hints=["模型发布"], published_at="2026-12-03")
        unique = state.unseen([first, alias])
        self.assertEqual(len(unique), 1)
        self.assertEqual(unique[0].hints, ["要闻", "模型发布"])
        self.assertTrue(unique[0].first_party)
        self.assertEqual(unique[0].published_at, "2026-12-03")
        keys = fingerprints(first)
        state.accept("daily:1", 1, keys)
        self.assertEqual(len(state.unseen([first])), 1)  # 202 is not delivery.
        state.settle("daily:1", keys, True)
        self.assertTrue(state.was_confirmed("daily:1"))
        self.assertEqual(state.unseen([first]), [])
        self.assertEqual(state.unseen([Candidate(first.title, "https://other.org/story", "别站")]), [])
        state.db.execute("UPDATE seen SET sent_at=?", (time.time() - RETENTION - 1,))
        state.db.commit()
        self.assertEqual(len(state.unseen([first])), 1)

    def test_x_attempt_budget_survives_failed_fetches_and_reopens(self):
        state = State(":memory:")
        self.addCleanup(state.close)
        self.assertTrue(state.reserve_x_poll("list:1", 100000))
        self.assertTrue(state.reserve_x_poll("list:1", 100001))
        self.assertFalse(state.reserve_x_poll("list:1", 100002))
        self.assertTrue(state.reserve_x_poll("list:2", 100002))
        self.assertTrue(state.reserve_x_poll("list:1", 100002 + 24 * 3600))

    def test_schedule_skips_missed_time(self):
        now = datetime(2026, 12, 3, 21, 16, tzinfo=BJ)
        self.assertEqual(next_run(now, schedule_times("21:15")), datetime(2026, 12, 4, 21, 15, tzinfo=BJ))
        self.assertEqual(schedule_times("21:15,09:00"), ["09:00", "21:15"])
        with self.assertRaises(ValueError):
            schedule_times("09:00,12:00,18:00,21:15")

    def test_bad_yaml_and_invalid_port_are_reported(self):
        from lunarvow_briefing.config import http_url
        self.assertFalse(http_url("http://host:invalid/rss"))
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "sections.yaml"
            for content in ("sections: [", "sections: [null]", "sections: [{name: a, sources: invalid}]"):
                path.write_text(content, encoding="utf-8")
                with self.assertRaises(ValueError):
                    load_config(path, {})


class ImageModelTests(unittest.TestCase):
    def picture(self, size=(2200, 1200), mode="RGB"):
        image = Image.effect_noise(size, 90).convert(mode)
        output = io.BytesIO()
        image.save(output, "PNG")
        return output.getvalue()

    def test_jpeg_size_dimensions_and_transparency(self):
        for mode in ("RGB", "RGBA"):
            encoded = compress(self.picture(mode=mode))
            image = Image.open(io.BytesIO(encoded))
            self.assertEqual(image.format, "JPEG")
            self.assertLessEqual(max(image.size), 1080)
            self.assertLessEqual(len(encoded), MAX_BYTES)
        with self.assertRaises(ValueError):
            compress(self.picture((32, 32)))

    def test_gif_first_frame(self):
        output = io.BytesIO()
        first = Image.new("RGB", (320, 180), "red")
        first.save(output, "GIF", save_all=True, append_images=[Image.new("RGB", (320, 180), "blue")], duration=100)
        image = Image.open(io.BytesIO(compress(output.getvalue())))
        self.assertGreater(image.getpixel((100, 100))[0], 200)

    def test_fifteen_image_budget_and_failed_download_keep_text(self):
        raw = self.picture((800, 450))
        class FakeFetcher:
            def get(self, url, **_):
                if url == "broken":
                    raise NetworkError("failed")
                return raw
        sections = [{"name": "要闻", "items": [{"title": f"新闻{i}", "_image_urls": ["ok", "ok2"]} for i in range(8)]},
                    {"name": "模型发布", "items": [{"title": "保留文字", "_image_urls": ["ok3"]}]}]
        attach_images(sections, FakeFetcher())
        self.assertEqual(sum(len(i["images"]) for s in sections for i in s["items"]), 15)
        self.assertEqual(sections[1]["items"][0]["images"], [])
        self.assertNotIn("_image_urls", sections[1]["items"][0])
        failed = [{"name": "要闻", "items": [{"title": "保留文字", "_image_urls": ["broken", "ok"]}]}]
        attach_images(failed, FakeFetcher())
        self.assertEqual(failed[0]["items"][0]["title"], "保留文字")
        self.assertEqual(len(failed[0]["items"][0]["images"]), 1)

    def test_image_discovery_filters_avatars_and_pixels(self):
        html = '<article><img src="/profile_images/avatar.png"><img src="/pixel.gif" width="1" height="1"><img src="/photo.jpg" width="900" height="600"></article>'
        self.assertEqual(html_images(html, "https://example.org/story"), ["https://example.org/photo.jpg"])

    def test_atom_and_freshness(self):
        from lunarvow_briefing.config import Source
        class FakeFetcher:
            def get(self, *_args, **_kwargs):
                return f'''<feed xmlns="http://www.w3.org/2005/Atom"><title>官方</title>
                <entry><title>新版本</title><link href="https://official.org/new"/><updated>{datetime.now(BJ).isoformat()}</updated><summary>版本3.0支持ARM64</summary></entry>
                <entry><title>旧版本</title><link href="https://official.org/old"/><updated>2000-01-01T00:00:00Z</updated></entry></feed>'''.encode()
        rows = Collector(FakeFetcher(), "").fetch(Source("官方", "rss", "https://official.org/feed", True), 20)
        self.assertEqual(len(rows), 1)
        self.assertEqual(rows[0].url, "https://official.org/new")
        self.assertIn("ARM64", rows[0].snippet)
        self.assertTrue(rows[0].published_at)

    def test_json_thought_and_fence_tolerance(self):
        self.assertEqual(parse_json('<think>{"items":["bad reasoning"]}</think>\n```json\n{"items":[]}\n```', "items"), {"items": []})

    def test_bad_summary_item_is_skipped_and_primary_links_win(self):
        members = [Candidate("主资料", "https://official.org/a", "官网", first_party=True, id="c1", images=["https://official.org/a.jpg"]),
                   Candidate("媒体", "https://media.org/b", "媒体", id="c2")]
        clusters = [Cluster("e1", "自定义", members), Cluster("e2", "自定义", members)]
        class FakeModel:
            def ask(self, *_):
                return {"items": [{"cluster_id": "e2", "title": 99},
                                  {"cluster_id": "e1", "title": "中文标题", "lead": "导语", "detail": "版本2.1要求3.11+",
                                   "urls": ["https://invented.org/", "https://media.org/b"], "image_refs": ["c1:0", "unknown:0"]}]}
        result = summarize(FakeModel(), clusters, Config([Section("自定义", 1, 3)]))
        self.assertEqual(len(result[0]["items"]), 1)
        item = result[0]["items"][0]
        self.assertEqual(item["urls"][0], "https://official.org/a")
        self.assertNotIn("https://invented.org/", item["urls"])
        self.assertEqual(item["_image_urls"], ["https://official.org/a.jpg"])

    def test_candidate_budget_does_not_starve_last_section(self):
        config = Config([Section("要闻", 1, 3), Section("游戏", 2, 3)], max_candidates=4)
        candidates = [Candidate(str(i), f"https://example.org/{i}", "源", hints=["要闻"], id=str(i)) for i in range(10)]
        candidates.append(Candidate("游戏", "https://example.org/game", "源", hints=["游戏"], id="game"))
        selected = balanced_candidates(candidates, config)
        self.assertEqual(len(selected), 4)
        self.assertIn("game", [c.id for c in selected])


class CloudServer:
    def __init__(self):
        self.requests = []
        self.runs = {}
        self.lose_first_ack = False
        self.enabled = True
        self.config_version = 1
        self.config_values = {}
        self.commands = []
        self.finished = []
        self.fail_finish = False
        self.finish_status = {}
        owner = self
        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *_):
                pass
            def reply(self, status, data):
                body = json.dumps(data).encode()
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)
            def do_GET(self):
                owner.requests.append(("GET", self.path, dict(self.headers), b""))
                if self.headers.get("Authorization") != "Bearer test-token":
                    self.reply(401, {})
                else:
                    self.reply(200, {"runs": list(owner.runs.values())})
            def do_POST(self):
                raw = self.rfile.read(int(self.headers["Content-Length"]))
                owner.requests.append(("POST", self.path, dict(self.headers), raw))
                if self.headers.get("Authorization") != "Bearer test-token":
                    self.reply(403, {})
                    return
                body = json.loads(raw)
                if self.path.split("?")[0].endswith(("/register", "/heartbeat")):
                    self.reply(200, {"plugin_id": body["plugin_id"], "enabled": owner.enabled,
                                     "config_version": owner.config_version, "config_values": owner.config_values,
                                     "pending_commands": owner.commands})
                    return
                if self.path.endswith("/finish"):
                    owner.finished.append((self.path, body))
                    self.reply(owner.finish_status.get(self.path.split("/")[-2], 503 if owner.fail_finish else 200), {})
                    return
                if not owner.enabled:
                    self.reply(409, {"error": "插件已在管理面板停用"})
                    return
                key = body["idempotency_key"]
                duplicate = key in owner.runs
                if not duplicate:
                    summary = body["summary_json"]
                    owner.runs[key] = {"id": len(owner.runs) + 1, "state": "sending", "created_at": datetime.now(BJ).isoformat(), "summary_json": summary}
                run = owner.runs[key]
                if owner.lose_first_ack and not duplicate:
                    self.reply(503, {})
                else:
                    self.reply(200, {"run_id": run["id"], "state": run["state"], "duplicate": duplicate})
        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()
        self.url = f"http://127.0.0.1:{self.server.server_port}"
    def close(self):
        self.server.shutdown()
        self.server.server_close()
        self.thread.join()


class ClientPipelineTests(unittest.TestCase):
    def setUp(self):
        self.server = CloudServer()
        self.addCleanup(self.server.close)
        self.client = LunarVow(Settings(cloud_url=self.server.url, plugin_token="test-token"))
        self.addCleanup(self.client.close)
        self.payload = build_push({"idempotency_key": "briefing:2026-12-03", "title": "今日热点", "trigger_kind": "scheduled",
                        "sections": [{"name": "要闻", "items": [{"title": "新闻", "lead": "导语", "detail": "详情2.1",
                                                                  "urls": ["https://example.org/a"], "source": "官网", "images": []}]}]})

    def test_register_and_disabled_skip_before_collect(self):
        self.assertTrue(self.client.register()["enabled"])
        self.server.enabled = False
        self.assertFalse(self.client.register()["enabled"])
        state = State(":memory:")
        self.addCleanup(state.close)
        with tempfile.TemporaryDirectory() as directory, patch("lunarvow_briefing.pipeline.Collector") as collector:
            result = run(Config([Section("要闻", 1, 3)]),
                         Settings(cloud_url=self.server.url, plugin_token="test-token"),
                         state, Path(directory), dry_run=False)
            self.assertIsNone(result)
            collector.assert_not_called()
        manifest = json.loads(next(r[3] for r in self.server.requests if r[1].endswith("/register")))
        self.assertEqual(manifest["plugin_id"], "hot-briefing")
        self.assertEqual(manifest["capabilities"], ["push_forward"])
        self.assertIn("topics", manifest["config_schema"])
        self.assertEqual([a["id"] for a in manifest["actions"]], ["run_now", "reconcile_now"])

    def test_partial_without_confirmed_target_does_not_mark_seen(self):
        state = State(":memory:")
        self.addCleanup(state.close)
        result = self.client.push(self.payload)
        candidate = Candidate("新闻", "https://example.org/a", "官网")
        key = self.payload["idempotency_key"]
        state.accept(key, result["run_id"], fingerprints(candidate))
        self.server.runs[key]["state"] = "partial"
        self.server.runs[key]["delivery_report"] = [{"state": "partial"}]
        self.client.reconcile(state)
        self.assertEqual(len(state.unseen([candidate])), 1)

    def test_bearer_body_and_idempotency(self):
        with patch.object(self.client.session, "request", wraps=self.client.session.request) as post:
            first = self.client.push(self.payload)
            second = self.client.push(self.payload)
            self.assertEqual(post.call_args.kwargs["timeout"], (6, 60))
        self.assertFalse(first["duplicate"])
        self.assertTrue(second["duplicate"])
        self.assertEqual(first["run_id"], second["run_id"])
        self.assertEqual(len(self.server.runs), 1)
        self.assertEqual([r[0] for r in self.server.requests], ["POST", "POST"])
        for method, path, headers, raw in self.server.requests:
            self.assertEqual(headers["Authorization"], "Bearer test-token")
            self.assertNotIn("X-CSRF-Token", headers)
            if method == "POST":
                self.assertEqual(path, "/api/plugins/v1/push")
                self.assertEqual(json.loads(raw), self.payload)
                self.assertEqual(headers["Content-Type"], "application/json")

    def test_lost_ack_retries_same_bytes_and_key(self):
        self.server.lose_first_ack = True
        result = self.client.push(self.payload)
        self.assertTrue(result["duplicate"])
        bodies = [r[3] for r in self.server.requests if r[0] == "POST"]
        self.assertEqual(len(bodies), 2)
        self.assertEqual(bodies[0], bodies[1])
        self.assertEqual(len(self.server.runs), 1)

    def test_disable_during_collection_returns_normal_skip(self):
        self.server.enabled = False
        with self.assertRaises(PluginDisabled):
            self.client.push(self.payload)
        self.assertEqual(self.server.runs, {})

    def test_accepted_is_not_sent_and_receipts_settle_fingerprints(self):
        state = State(":memory:")
        self.addCleanup(state.close)
        candidate = Candidate("新闻", "https://example.org/a", "官网")
        result = self.client.push(self.payload)
        keys = fingerprints(candidate)
        key = self.payload["idempotency_key"]
        state.accept(key, result["run_id"], keys)
        self.client.reconcile(state)
        self.assertEqual(len(state.unseen([candidate])), 1)
        self.server.runs[key]["delivery_report"] = [{"state": "confirmed"}]
        self.client.reconcile(state)
        self.assertEqual(state.unseen([candidate]), [])
        self.assertTrue(state.was_confirmed(key))

    def test_duplicate_archive_distinguishes_lost_ack_from_different_news(self):
        self.server.lose_first_ack = True
        result = self.client.push(self.payload)
        self.assertTrue(result["duplicate"])
        self.assertTrue(self.client.matches_archive(result["run_id"], self.payload))
        other = json.loads(json.dumps(self.payload))
        other["summary_json"]["sections"][0]["items"][0]["detail"] = "另一次请求的不同新闻事实"
        self.assertFalse(self.client.matches_archive(result["run_id"], other))

    def test_failed_receipt_does_not_mark_seen(self):
        state = State(":memory:")
        self.addCleanup(state.close)
        candidate = Candidate("未送达", "https://example.org/f", "官网")
        result = self.client.push(self.payload)
        key = self.payload["idempotency_key"]
        state.accept(key, result["run_id"], fingerprints(candidate))
        self.server.runs[key]["state"] = "failed"
        self.client.reconcile(state)
        self.assertEqual(len(state.unseen([candidate])), 1)
        self.assertEqual(state.pending(), [])

    def test_endpoint_preserves_internal_http_and_query(self):
        self.assertEqual(endpoint("http://gateway:3000/v1?api-version=1", "chat/completions"), "http://gateway:3000/v1/chat/completions?api-version=1")

    def test_full_mock_dry_run_x_failure_and_beijing_keys(self):
        config = Config([Section("自定义板块", 1, 4), Section("开发专区", 2, 3)])
        state = State(":memory:")
        self.addCleanup(state.close)
        with tempfile.TemporaryDirectory() as directory, demo(config) as (mock_config, settings):
            output = Path(directory)
            payload = run(mock_config, settings, state, output, dry_run=True, scheduled=True,
                          now=datetime(2026, 12, 3, 23, 0, tzinfo=BJ) + timedelta(hours=2))
            self.assertEqual(payload["idempotency_key"], "hot-briefing:2026-12-04:01:00")
            self.assertEqual(payload["trigger_kind"], "scheduled")
            self.assertEqual(payload["summary_json"]["sections"][0]["name"], "自定义板块")
            self.assertEqual([s["name"] for s in payload["summary_json"]["sections"]], ["自定义板块", "开发专区"])
            self.assertEqual(sum(len(s["items"]) for s in payload["summary_json"]["sections"]), 2)
            first = payload["summary_json"]["sections"][0]["items"][0]
            self.assertEqual(set(first), {"title", "lead", "detail", "urls", "source"})
            self.assertEqual(len(first["urls"]), 2)  # official + media, same event
            self.assertTrue(payload["nodes"][-2]["images"][0].startswith("base64://"))
            self.assertTrue(payload["nodes"][0]["text"].startswith("📋 概览"))
            self.assertEqual(payload["item_count"], 2)
            self.assertNotIn("base64://", json.dumps(payload["summary_json"]))
            self.assertEqual(len(list(output.glob("*.json"))), 1)
            self.assertEqual(len(list(output.glob("*.md"))), 1)
            self.assertEqual(state.pending(), [])
            self.assertEqual(self.server.requests, [])  # dry-run never calls cloud, even session.



class V2RuntimeTests(unittest.TestCase):
    def setUp(self):
        self.server = CloudServer()
        self.addCleanup(self.server.close)
        self.settings = Settings(cloud_url=self.server.url, plugin_token="test-token")
        self.client = LunarVow(self.settings)
        self.addCleanup(self.client.close)
        self.state = State(":memory:")
        self.addCleanup(self.state.close)
        self.config = Config([Section("要闻", 1, 4, sources=(Source("源", "rss", "http://example.org/rss"),)),
                              Section("游戏", 2, 2, sources=(Source("X", "rss", "http://example.org/x", is_x=True),))])
        self.calls = []
        self.runtime = Runtime(self.client, self.state, make_manifest(self.settings, self.config), normalize_values,
                               lambda *args: self.calls.append(args) or "已提交 2 条新闻，run_id=9")
        self.addCleanup(self.runtime.close)
        self.runtime.apply(self.client.register(self.runtime.manifest))

    def wait_jobs(self):
        for worker in self.runtime.workers:
            worker.join(5)
            self.assertFalse(worker.is_alive())
        self.runtime.flush()

    def test_schema_uses_supported_types_and_defaults(self):
        schema = self.runtime.manifest["config_schema"]
        self.assertEqual(schema["schedule_times"]["default"], ["08:30", "21:15"])
        self.assertEqual(schema["topics"]["item_type"], "object")
        self.assertEqual(schema["topics"]["items"]["max_items"]["max"], 10)
        self.assertEqual(HEARTBEAT_SECONDS, 30)

    def test_heartbeat_updates_times_topics_and_recalculates_due(self):
        old_due = self.runtime.due
        self.server.config_version = 2
        self.server.config_values = {"schedule_times": ["03:41", "15:42", "23:59"], "topics": [
            {"name": "要闻", "keywords": "+AI,!广告,模型", "max_items": 1, "enabled": True},
            {"name": "游戏", "keywords": "", "max_items": 2, "enabled": False}],
            "extra_rss_urls": ["http://example.org/extra"]}
        self.runtime.heartbeat_once()
        self.assertEqual(self.runtime.snapshot()["schedule_times"], ["03:41", "15:42", "23:59"])
        self.assertNotEqual(old_due, self.runtime.due)
        merged = merge_config(self.config, self.runtime.snapshot())
        self.assertEqual([s.name for s in merged.sections], ["要闻"])
        self.assertEqual(merged.sections[0].max_items, 1)
        self.assertTrue(merged.sections[0].matches("AI模型"))
        self.assertFalse(merged.sections[0].matches("AI模型广告"))
        self.assertEqual(len(merged.sections[0].sources), 2)
        self.assertEqual(self.state.remote_config()["config_version"], 2)

    def test_pull_run_now_and_reconcile_commands_finish(self):
        for cid, action in [(11, "run_now"), (12, "reconcile_now")]:
            self.server.commands = [{"id": cid, "action_id": action, "payload": {}}]
            self.runtime.heartbeat_once()
            self.wait_jobs()
        self.assertEqual(len(self.calls), 2)
        self.assertFalse(self.calls[0][3])
        self.assertTrue(all(r[1]["state"] == "completed" for r in self.server.finished))
        self.assertIn("run_id=9", self.server.finished[0][1]["result"])

    def test_disabled_skips_scheduled_and_manual_but_heartbeats_continue(self):
        self.server.enabled = False
        self.server.commands = [{"id": 13, "action_id": "run_now", "payload": {}}]
        self.runtime.heartbeat_once()
        self.runtime.scheduled_tick(self.runtime.due)
        self.wait_jobs()
        self.assertFalse(self.calls)
        self.assertEqual(self.server.finished[-1][1]["state"], "failed")
        self.server.enabled = True
        self.runtime.heartbeat_once()
        self.assertTrue(self.runtime.is_enabled())

    def test_duplicate_command_does_not_repeat_and_failed_receipt_retries(self):
        self.server.commands = [{"id": 14, "action_id": "run_now", "payload": {}}]
        self.server.fail_finish = True
        self.runtime.heartbeat_once()
        self.wait_jobs()
        self.server.fail_finish = False
        self.runtime.heartbeat_once()
        self.wait_jobs()
        self.assertEqual(len(self.calls), 1)
        self.assertFalse(self.state.command_outbox())

    def test_busy_fails_without_blocking_heartbeat_or_config(self):
        started, release = threading.Event(), threading.Event()
        def slow(*args):
            started.set()
            release.wait(5)
            return "完成"
        self.runtime.action = slow
        self.runtime.execute(20, "run_now", background=True)
        self.assertTrue(started.wait(1))
        try:
            result = self.runtime.execute(21, "run_now")
            self.assertEqual(result, {"state": "failed", "result": "当前已有简报任务正在运行"})
            self.server.config_version = 3
            self.server.config_values = {"enable_images": False}
            self.runtime.heartbeat_once()
            self.assertFalse(self.runtime.snapshot()["enable_images"])
        finally:
            release.set()
        self.wait_jobs()

    def test_restart_restores_config_commands_and_interrupted_jobs(self):
        with tempfile.TemporaryDirectory() as directory:
            file = Path(directory) / "state.sqlite3"
            state = State(file)
            state.save_config(8, False, self.runtime.snapshot())
            state.claim_command("done")
            state.complete_command("done", "completed", "已完成")
            state.claim_command("interrupted")
            state.close()
            state = State(file)
            try:
                restored = Runtime(self.client, state, self.runtime.manifest, normalize_values, lambda *_: self.fail("重复执行"))
                self.assertEqual(restored.version, 8)
                self.assertFalse(restored.enabled)
                self.assertEqual(restored.execute("done", "run_now")["result"], "已完成")
                self.assertEqual(restored.execute("interrupted", "run_now")["state"], "failed")
            finally:
                state.close()

    def test_extra_sources_empty_topics_and_x_switch(self):
        values = default_values(self.config, self.settings) | {"topics": [], "enable_x_sources": False}
        merged = merge_config(self.config, values)
        self.assertEqual(len(merged.sections), 2)
        self.assertFalse(merged.sections[1].sources)
        values["topics"] = [{"name": "新增", "keywords": "", "max_items": 3, "enabled": True}]
        self.assertEqual(len(merge_config(self.config, values).sections[0].sources), 1)

    def test_images_switch_and_budget_in_full_pipeline(self):
        with tempfile.TemporaryDirectory() as directory, demo(self.config) as (config, settings):
            values = default_values(config, settings) | {"enable_images": False}
            payload = run(config, settings, self.state, Path(directory), dry_run=True, dynamic=values)
            self.assertFalse(any(n.get("images") for n in payload["nodes"]))
            self.assertTrue(validate_payload(payload))

    def test_payload_rejects_inline_summary_oversize_images_and_count(self):
        payload = build_push({"idempotency_key": "test", "title": "测试", "trigger_kind": "manual", "sections": [
            {"name": "要闻", "items": [{"title": "新闻", "lead": "导语", "detail": "详情", "urls": ["https://example.org"], "source": "源"}]}]})
        for images in (["https://example.org/a.jpg"] * 16, ["base64://" + base64.b64encode(b"x" * ((2 << 20) + 1)).decode()]):
            payload["nodes"][0]["images"] = images
            with self.assertRaises(PushError):
                validate_payload(payload)
        payload["nodes"][0]["images"] = []
        payload["summary_json"]["title"] = "data:image/png;base64,x"
        with self.assertRaises(PushError):
            validate_payload(payload)

    def test_multiple_schedule_slots_and_manual_keys_are_distinct(self):
        with tempfile.TemporaryDirectory() as directory, demo(self.config) as (config, settings):
            now = datetime(2026, 12, 5, 8, 30, tzinfo=BJ)
            morning = run(config, settings, self.state, Path(directory), dry_run=True, scheduled=True, now=now, clock="08:30")
            evening = run(config, settings, self.state, Path(directory), dry_run=True, scheduled=True, now=now, clock="21:15")
            manual = run(config, settings, self.state, Path(directory), dry_run=True, now=now)
            self.assertEqual(morning["idempotency_key"], "hot-briefing:2026-12-05:08:30")
            self.assertNotEqual(morning["idempotency_key"], evening["idempotency_key"])
            self.assertIn("manual:20261205T083000", manual["idempotency_key"])

    def test_run_now_full_loopback_pipeline_reports_real_receipt(self):
        from dataclasses import replace
        with tempfile.TemporaryDirectory() as directory, demo(self.config) as (config, settings):
            settings = replace(settings, cloud_url=self.server.url, plugin_token="test-token")
            def action(action_id, values, payload, scheduled, clock):
                result = run(config, settings, self.state, Path(directory), dry_run=False, registered=True,
                             dynamic=values, scheduled=scheduled, clock=clock)
                return f"已提交 {result['item_count']} 条新闻，run_id={result['_receipt']['run_id']}"
            runtime = Runtime(self.client, self.state, make_manifest(settings, config), normalize_values, action)
            runtime.apply(self.client.register(runtime.manifest))
            try:
                self.server.commands = [{"id": "real", "action_id": "run_now", "payload": {}}]
                runtime.heartbeat_once()
                runtime.close()
                runtime.flush()
                self.assertEqual(len(self.server.runs), 1)
                self.assertIn("2 条新闻，run_id=1", self.server.finished[-1][1]["result"])
                pushes = [json.loads(r[3]) for r in self.server.requests if r[1].endswith("/push")]
                self.assertEqual(pushes[0]["trigger_kind"], "manual")
                self.assertTrue(pushes[0]["idempotency_key"].startswith("hot-briefing:manual:"))
            finally:
                runtime.close()

    def test_action_exception_is_failed_and_does_not_expose_secrets(self):
        def broken(*_):
            raise RuntimeError("secret-token-in-exception")
        self.runtime.action = broken
        with self.assertLogs("lunarvow_briefing.runtime", level="ERROR") as logs:
            result = self.runtime.execute("bad", "run_now")
        self.assertEqual(result["state"], "failed")
        self.assertNotIn("secret-token", str(logs.output) + result["result"])

    def test_scheduler_passes_slot_and_does_not_repeat(self):
        due = self.runtime.due
        self.runtime.scheduled_tick(due)
        self.wait_jobs()
        self.runtime.scheduled_tick(due)
        self.assertEqual(len(self.calls), 1)
        self.assertTrue(self.calls[0][3])
        self.assertEqual(self.calls[0][4], due.strftime("%H:%M"))
        self.assertEqual(self.calls[0][2]["scheduled_at"], due.isoformat())

    def test_serve_keeps_heartbeat_while_job_is_running(self):
        started, release = threading.Event(), threading.Event()
        def slow(*_):
            started.set()
            release.wait(5)
            return "完成"
        self.runtime.action = slow
        self.server.commands = [{"id": "long", "action_id": "run_now", "payload": {}}]
        with patch("lunarvow_briefing.runtime.HEARTBEAT_SECONDS", .05):
            service = threading.Thread(target=self.runtime.serve)
            service.start()
            try:
                self.assertTrue(started.wait(2))
                deadline = time.monotonic() + 2
                while time.monotonic() < deadline:
                    heartbeats = [r for r in self.server.requests if r[1].endswith("/heartbeat")]
                    if len(heartbeats) >= 3:
                        break
                    time.sleep(.02)
                self.assertGreaterEqual(len(heartbeats), 3)
            finally:
                self.runtime.stop.set()
                release.set()
                service.join(5)
            self.assertFalse(service.is_alive())

    def test_invalid_panel_values_keep_last_config_and_consume_commands(self):
        old = self.runtime.snapshot()
        invalids = [{"schedule_times": ["01:00", "02:00", "03:00", "04:00"]},
                    {"schedule_times": []}, {"extra_rss_urls": [""]},
                    {"topics": [{"name": "", "keywords": "", "max_items": 4, "enabled": True}]},
                    {"schedule_times": "secret-value-never-log"}]
        for i, invalid in enumerate(invalids):
            with self.subTest(invalid=i):
                self.server.config_version = i + 2
                self.server.config_values = invalid
                self.server.commands = [{"id": f"bad-config-{i}", "action_id": "run_now", "payload": {}}]
                with self.assertLogs("lunarvow_briefing.runtime", level="WARNING") as logs:
                    self.runtime.heartbeat_once()
                self.wait_jobs()
                self.assertEqual(self.runtime.snapshot(), old)
                self.assertEqual(self.state.remote_config()["config_values"], old)
                self.assertEqual(self.server.finished[-1][1]["state"], "completed")
                self.assertIn("保留上一份有效配置", str(logs.output))
                self.assertNotIn("secret-value", str(logs.output))
        self.assertEqual(len(self.calls), len(invalids))
        self.server.enabled = False
        self.server.commands = [{"id": "invalid-disabled", "action_id": "run_now", "payload": {}}]
        with self.assertLogs("lunarvow_briefing.runtime", level="WARNING"):
            self.runtime.heartbeat_once()
        self.assertFalse(self.runtime.enabled)
        self.assertFalse(self.state.remote_config()["enabled"])
        self.assertEqual(self.server.finished[-1][1]["state"], "failed")
        self.assertEqual(len(self.calls), len(invalids))

    def test_null_panel_values_preserve_custom_config_and_consume_commands(self):
        self.server.config_version = 2
        self.server.config_values = {"schedule_times": ["05:37"], "enable_images": False}
        self.runtime.heartbeat_once()
        old = self.runtime.snapshot()
        self.server.config_version = 3
        self.server.config_values = None
        self.server.commands = [{"id": "null-config", "action_id": "run_now", "payload": {}}]
        self.runtime.heartbeat_once()
        self.wait_jobs()
        self.assertEqual(self.runtime.snapshot(), old)
        self.assertEqual(self.calls[-1][1], old)
        self.assertEqual(self.server.finished[-1][1]["state"], "completed")

    def test_first_register_invalid_config_still_reaches_heartbeat_and_command(self):
        self.server.config_version = 8
        self.server.config_values = {"schedule_times": []}
        self.server.commands = [{"id": "first-invalid", "action_id": "run_now", "payload": {}}]
        def action(*args):
            self.calls.append(args)
            self.runtime.stop.set()
            return "完成"
        self.runtime.action = action
        with self.assertLogs("lunarvow_briefing.runtime", level="WARNING"):
            self.runtime.serve()
        self.runtime.flush()
        self.assertEqual(len(self.calls), 1)
        self.assertEqual(self.state.command("first-invalid")["state"], "completed")

    def test_finish_terminal_4xx_skip_head_and_deliver_next(self):
        for status in (400, 404):
            old, new = f"old-{status}", f"new-{status}"
            for cid in (old, new):
                self.state.claim_command(cid)
                self.state.complete_command(cid, "completed", "完成")
            self.server.finish_status[old] = status
            with self.assertLogs("lunarvow_briefing.runtime", level="WARNING"):
                self.runtime.flush()
            self.assertFalse(self.state.command_outbox())
            self.assertEqual(self.server.finished[-1][0], f"/api/plugins/v1/commands/{new}/finish")

    def test_finish_transient_status_preserves_head_and_30s_retry(self):
        for status in (401, 429, 503):
            with self.subTest(status=status):
                cid = f"retry-{status}"
                self.state.claim_command(cid)
                self.state.complete_command(cid, "completed", "完成")
                self.server.finish_status[cid] = status
                self.runtime.retry_finish_at = 0
                with self.assertLogs("lunarvow_briefing.runtime", level="WARNING"):
                    self.runtime.flush()
                self.assertIn(cid, [row[0] for row in self.state.command_outbox()])
                self.assertGreater(self.runtime.retry_finish_at, time.monotonic() + 28)
                count = len(self.server.finished)
                self.runtime.flush()
                self.assertEqual(len(self.server.finished), count)
                self.server.finish_status[cid] = 200
                self.runtime.retry_finish_at = 0
                self.runtime.flush()
                self.assertFalse(self.state.command_outbox())


if __name__ == "__main__":
    unittest.main()
