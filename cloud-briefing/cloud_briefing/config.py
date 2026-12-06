from __future__ import annotations

import os
import re
from dataclasses import dataclass, field
from datetime import timedelta, timezone
from urllib.parse import urlsplit

BJ = timezone(timedelta(hours=8), "Asia/Shanghai")


class ConfigError(ValueError):
    """Safe, locally authored configuration validation message; never includes input values."""
    pass


def http_url(value):
    try:
        parsed = urlsplit(value)
        _ = parsed.port
        return parsed.scheme in {"http", "https"} and bool(parsed.hostname) and parsed.username is None
    except (ValueError, TypeError, AttributeError):
        return False


@dataclass
class Candidate:
    title: str
    url: str
    source: str
    snippet: str = ""
    images: list = field(default_factory=list)
    first_party: bool = False
    hints: list = field(default_factory=list)
    id: str = ""
    body: str = ""
    published_at: str = ""


@dataclass
class Settings:
    cloud_url: str = ""
    plugin_id: str = "cloud-briefing"
    plugin_token: str = ""
    llm_url: str = ""
    llm_key: str = ""
    llm_model: str = ""
    proxy: str = ""
    cloud_proxy: str = ""
    mode: str = "pull"
    server_host: str = "0.0.0.0"
    server_port: int = 8090
    server_token: str = ""
    search_url: str = ""
    search_key: str = ""
    search_provider: str = "brave"

    @classmethod
    def from_env(cls):
        fields = {"cloud_url": "LUNARVOW_BASE_URL", "plugin_id": "LUNARVOW_PLUGIN_ID", "plugin_token": "LUNARVOW_PLUGIN_TOKEN",
                  "llm_url": "LLM_BASE_URL", "llm_key": "LLM_API_KEY", "llm_model": "LLM_MODEL",
                  "proxy": "BRIEFING_HTTP_PROXY", "cloud_proxy": "LUNARVOW_HTTP_PROXY", "mode": "PLUGIN_MODE",
                  "server_host": "PLUGIN_SERVER_HOST", "server_token": "PLUGIN_SERVER_BEARER_TOKEN",
                  "search_url": "SEARCH_API_URL", "search_key": "SEARCH_API_KEY", "search_provider": "SEARCH_PROVIDER"}
        defaults = cls()
        values = {key: os.getenv(env, getattr(defaults, key)) for key, env in fields.items()}
        values["server_port"] = int(os.getenv("PLUGIN_SERVER_PORT", "8090"))
        if values["mode"] not in {"pull", "http"}:
            raise ValueError("PLUGIN_MODE 须为 pull 或 http")
        return cls(**values)


def normalize_values(values):
    if not isinstance(values, dict):
        raise ConfigError("config_values 须为对象")
    result = dict(values)
    times = values["schedule_times"]
    if not isinstance(times, list) or not 1 <= len(times) <= 3 or any(not isinstance(t, str) or not re.fullmatch(r"(?:[01][0-9]|2[0-3]):[0-5][0-9]", t) for t in times):
        raise ConfigError("推送时间须为1～3个 HH:MM 时刻")
    result["schedule_times"] = sorted(set(times))
    topics = values["topics"]
    if not isinstance(topics, list) or len(topics) > 30 or any(not isinstance(t, str) or not t.strip() or len(t) > 100 for t in topics):
        raise ConfigError("主题须为非空文本列表，最多30个")
    if type(values["max_items"]) is not int or not 3 <= values["max_items"] <= 30:
        raise ConfigError("单次条数须为3～30")
    if type(values["fetch_article"]) is not bool or not isinstance(values["llm_model"], str):
        raise ConfigError("原文开关或模型配置无效")
    sources = values["sources"]
    if not isinstance(sources, list) or len(sources) > 50:
        raise ConfigError("信源须为列表，最多50个")
    for s in sources:
        if not isinstance(s, dict) or s.get("kind") not in {"rss", "hot_json"} or not isinstance(s.get("url"), str) or not http_url(s["url"]):
            raise ConfigError("信源类型或地址无效")
        if any(not isinstance(s.get(k), str) for k in ("name", "topic_hint")) or type(s.get("enabled")) is not bool:
            raise ConfigError("信源名称、主题或状态无效")
    return result
