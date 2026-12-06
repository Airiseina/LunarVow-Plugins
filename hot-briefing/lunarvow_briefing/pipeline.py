from __future__ import annotations

import base64
import json
import logging
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime
from pathlib import Path

from .client import LunarVow, PluginDisabled
from .config import BJ, Config, Settings, default_values, merge_config, normalize_values
from .images import attach_images
from .llm import Model, balanced_candidates, cluster_events, summarize
from .net import Fetcher
from .sources import Collector, enrich
from .state import State, fingerprints

LOG = logging.getLogger(__name__)


def render_preview(payload: dict, output: Path) -> tuple[Path, Path]:
    output.mkdir(parents=True, exist_ok=True)
    stem = payload["idempotency_key"].replace(":", "-")
    json_path = output / f"{stem}.json"
    md_path = output / f"{stem}.md"
    json_path.write_text(json.dumps(payload, ensure_ascii=False, indent=2), encoding="utf-8")
    lines = ["# " + payload["title"], "", "## 📋 概览", ""]
    index = 0
    for section in payload["sections"]:
        lines += [f"### 【{section['name']}】", ""]
        for item in section["items"]:
            index += 1
            lines.append(f"- #{index} {item['title']}")
        lines.append("")
    index = 0
    for section in payload["sections"]:
        for item in section["items"]:
            index += 1
            lines += [f"## #{index} 【{section['name']}】{item['title']}", "", item["lead"], "", item["detail"], "",
                      "来源：" + item["source"], ""]
            lines += [f"- {url}" for url in item["urls"]]
            for i, encoded in enumerate(item["images"]):
                image_dir = output / f"{stem}-images"
                image_dir.mkdir(exist_ok=True)
                image = image_dir / f"{index}-{i + 1}.jpg"
                image.write_bytes(base64.b64decode(encoded.removeprefix("base64://")))
                lines += ["", f"![配图 {i + 1}]({image_dir.name}/{image.name})"]
            lines.append("")
    md_path.write_text("\n".join(lines), encoding="utf-8")
    return json_path, md_path


def build_push(edition: dict) -> dict:
    sections = [s for s in edition["sections"] if s["items"]]
    count = sum(len(s["items"]) for s in sections)
    name = "本地多源热点简报"
    nodes = [{"name": name, "text": f"📋 概览\n{edition['title']}\n精选 {count} 条 · {len(sections)} 个板块"}]
    index = 0
    for section in sections:
        directory = [f"【{section['name']}】"]
        for item in section["items"]:
            index += 1
            directory.append(f"#{index} {item['title']}")
        nodes.append({"name": name, "text": "\n".join(directory)})
    index = 0
    fallback = [edition["title"]]
    for section in sections:
        for item in section["items"]:
            index += 1
            text = [f"#{index} 【{section['name']}】{item['title']}", item["lead"], item["detail"],
                    "来源：" + item["source"], *item["urls"]]
            nodes.append({"name": name, "text": "\n\n".join(text), "images": item.get("images", [])})
            if index <= 10:
                fallback.append(f"#{index} {item['title'][:80]}\n" + "\n".join(item["urls"][:1]))
    summary = {"title": edition["title"], "sections": [
        {"name": s["name"], "items": [{k: item[k] for k in ("title", "lead", "detail", "urls", "source")}
                                     for item in s["items"]]} for s in sections]}
    return {k: edition[k] for k in ("idempotency_key", "trigger_kind", "title")} | {
        "item_count": count, "nodes": nodes, "fallback_text": "\n\n".join(fallback), "summary_json": summary}


def run(config: Config, settings: Settings, state: State, output: Path, *, dry_run: bool,
        scheduled: bool = False, now: datetime | None = None, clock: str | None = None,
        dynamic: dict | None = None, registered: bool = False, can_push=lambda: True) -> dict | None:
    now = (now or datetime.now(BJ)).astimezone(BJ)
    day = now.strftime("%Y-%m-%d")
    key = f"{settings.plugin_id}:{day}:{clock or now.strftime('%H:%M')}" if scheduled else f"{settings.plugin_id}:manual:" + now.strftime("%Y%m%dT%H%M%S%f")
    cloud = None if dry_run else LunarVow(settings)
    try:
        state.prune()
        if cloud:
            if not registered:
                from .manifest import manifest
                response = cloud.register(manifest(settings, config))
                if not response["enabled"]:
                    return None
                dynamic = normalize_values(default_values(config, settings) | response.get("config_values", {}))
                state.save_config(response["config_version"], response["enabled"], dynamic)
            cloud.reconcile(state)
            if scheduled and state.was_confirmed(key):
                LOG.info("当日定时简报已确认送达，跳过重复采集与总结")
                return None
        dynamic = dynamic or default_values(config, settings)
        config = merge_config(config, dynamic)
        if not can_push():
            return None
        fetcher = Fetcher(settings.proxy)
        candidates = state.unseen(Collector(fetcher, settings.newsnow_url).collect(config, state))
        candidates = balanced_candidates(candidates, config)
        LOG.info("收集到 %d 条未推候选", len(candidates))
        if not candidates:
            return None
        model = Model(settings)
        clusters = cluster_events(model, candidates, config)
        # Only selected events need article HTTP requests; X outage cannot consume these slots.
        members = {m.id: m for c in clusters for m in c.members[:3]}
        with ThreadPoolExecutor(max_workers=4) as pool:
            list(pool.map(lambda c: enrich(c, fetcher), members.values()))
        sections = summarize(model, clusters, config)
        if not sections:
            LOG.warning("本轮没有有效新闻，不占用云端当日名额")
            return None
        attach_images(sections, fetcher, dynamic["max_images"] if dynamic["enable_images"] else 0)
        used = {member for s in sections for item in s["items"] for member in item.pop("_members", [])}
        payload = {"idempotency_key": key, "title": f"LunarVow 热点简报 · {day}",
                   "trigger_kind": "scheduled" if scheduled else "manual", "sections": sections}
        paths = render_preview(payload, output)
        payload = build_push(payload)
        paths[0].write_text(json.dumps(payload, ensure_ascii=False, indent=2), encoding="utf-8")
        LOG.info("预览已输出：%s；%s", paths[0], paths[1])
        if cloud:
            if not can_push():
                return None
            try:
                result = cloud.push(payload)
            except PluginDisabled:
                LOG.info("插件已在管理面板停用，本轮跳过")
                return None
            keys = list(dict.fromkeys(k for c in candidates if c.id in used for k in fingerprints(c)))
            if not result.get("duplicate") or cloud.matches_archive(result["run_id"], payload):
                state.accept(key, result["run_id"], keys)
            cloud.reconcile(state)
            # A duplicate may refer to an older payload; never mark new candidates as delivered.
            LOG.info("云端已接收：run=%s state=%s duplicate=%s（入队不等于已送达）",
                     result["run_id"], result["state"], bool(result.get("duplicate")))
            payload["_receipt"] = result
        return payload
    finally:
        if cloud:
            cloud.close()
