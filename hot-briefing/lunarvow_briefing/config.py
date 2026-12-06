from __future__ import annotations

import logging
import os
import re
from dataclasses import dataclass, field
from datetime import timedelta, timezone
from pathlib import Path
from urllib.parse import urlsplit

import yaml

BJ = timezone(timedelta(hours=8), "Asia/Shanghai")
LOG = logging.getLogger(__name__)


class ConfigError(ValueError):
    """Safe, locally authored configuration validation message; never includes input values."""
    pass


def http_url(value: str) -> bool:
    try:
        parsed = urlsplit(value)
        _ = parsed.port
        return parsed.scheme in {"http", "https"} and bool(parsed.hostname) and parsed.username is None
    except ValueError:
        return False


def expand(value: str, env: dict[str, str]) -> str:
    return re.sub(r"\$\{([A-Za-z_][A-Za-z0-9_]*)(?::-(.*?))?\}",
                  lambda m: env.get(m[1]) or m[2] or m[0], value)


@dataclass(frozen=True)
class Source:
    name: str
    kind: str
    address: str
    first_party: bool = False
    is_x: bool = False
    max_age_hours: int = 72

    @property
    def key(self) -> str:
        return f"{self.kind}:{self.address}"


@dataclass(frozen=True)
class Section:
    name: str
    priority: int
    max_items: int
    keywords: tuple[str, ...] = ()
    sources: tuple[Source, ...] = ()

    def matches(self, text: str) -> bool:
        text = text.casefold()
        words = [w for w in self.keywords if not w.startswith(("+", "!"))]
        return (all(w[1:].casefold() in text for w in self.keywords if w.startswith("+"))
                and not any(w[1:].casefold() in text for w in self.keywords if w.startswith("!"))
                and (not words or any(w.casefold() in text for w in words)))


@dataclass
class Config:
    sections: list[Section]
    max_candidates: int = 80
    per_source_limit: int = 20


def load_config(path: Path, env: dict[str, str] | None = None) -> Config:
    env = dict(os.environ) if env is None else env
    with path.open(encoding="utf-8") as stream:
        try:
            raw = yaml.safe_load(stream)
        except yaml.YAMLError:
            raise ValueError("sections.yaml 的 YAML 语法无效") from None
    if not isinstance(raw, dict) or not isinstance(raw.get("sections"), list):
        raise ValueError("sections.yaml 必须包含 sections 数组")
    sections = []
    for i, entry in enumerate(raw["sections"]):
        if not isinstance(entry, dict):
            raise ValueError("每个板块须为对象")
        name = str(entry.get("name", "")).strip()
        if not name or any(s.name == name for s in sections):
            raise ValueError("板块名称不能为空或重复")
        keywords = entry.get("keywords", [])
        if not isinstance(keywords, list) or any(not isinstance(w, str) or not w.strip("+! ") for w in keywords):
            raise ValueError(f"板块 {name} 的 keywords 须为非空字符串数组")
        sources = []
        entries = entry.get("sources", [])
        if not isinstance(entries, list):
            raise ValueError(f"板块 {name} 的 sources 须为数组")
        for item in entries:
            if not isinstance(item, dict):
                raise ValueError(f"板块 {name} 的每个信源须为对象")
            if not item.get("enabled", True):
                continue
            kind = item.get("kind", "rss")
            address = expand(str(item.get("url" if kind == "rss" else "platform", "")), env)
            is_x = bool(item.get("is_x", False)) or "/twitter/" in address
            if is_x and "${" in address:
                LOG.info("X 信源未配置 List ID，跳过：%s", item.get("name", name))
                continue
            if kind not in {"rss", "newsnow", "trendradar_hot"} or not address or (kind == "rss" and not http_url(address)):
                raise ValueError(f"板块 {name} 的信源类型或地址无效")
            sources.append(Source(str(item.get("name", address if kind != "rss" else name)), kind,
                                  address, bool(item.get("first_party", False)), is_x,
                                  int(item.get("max_age_hours", 72))))
        limit = int(entry.get("max_items", 4))
        if limit < 1:
            raise ValueError(f"板块 {name} 的 max_items 必须大于零")
        sections.append(Section(name, int(entry.get("priority", i)), limit,
                                tuple(w.strip() for w in keywords), tuple(sources)))
    settings = raw.get("settings", {})
    if not isinstance(settings, dict):
        raise ValueError("settings 须为对象")
    config = Config(sorted(sections, key=lambda s: s.priority),
                    int(settings.get("max_candidates", 80)), int(settings.get("per_source_limit", 20)))
    if not sections or config.max_candidates < 1 or config.per_source_limit < 1:
        raise ValueError("至少需要一个板块，采集数量须大于零")
    return config


@dataclass
class Candidate:
    title: str
    url: str
    source: str
    snippet: str = ""
    images: list[str] = field(default_factory=list)
    first_party: bool = False
    hints: list[str] = field(default_factory=list)
    id: str = ""
    body: str = ""
    published_at: str = ""


@dataclass
class Settings:
    llm_url: str = ""
    llm_key: str = ""
    llm_model: str = ""
    cloud_url: str = ""
    plugin_id: str = "hot-briefing"
    plugin_token: str = ""
    proxy: str = ""
    cloud_proxy: str = ""
    newsnow_url: str = "https://newsnow.busiyi.world/api/s"
    schedule: str = "08:30,21:15"

    @classmethod
    def from_env(cls) -> Settings:
        return cls(*(os.getenv(k, default) for k, default in [
            ("LLM_BASE_URL", ""), ("LLM_API_KEY", ""), ("LLM_MODEL", ""),
            ("LUNARVOW_BASE_URL", ""), ("LUNARVOW_PLUGIN_ID", "hot-briefing"),
            ("LUNARVOW_PLUGIN_TOKEN", ""), ("BRIEFING_HTTP_PROXY", ""),
            ("LUNARVOW_HTTP_PROXY", ""), ("NEWSNOW_API_URL", "https://newsnow.busiyi.world/api/s"),
            ("BRIEFING_SCHEDULE", "08:30,21:15")]))


def default_values(config: Config, settings: Settings) -> dict:
    return {"schedule_times": parse_times(settings.schedule),
            "topics": [{"name": s.name, "keywords": ",".join(s.keywords),
                        "max_items": min(10, s.max_items), "enabled": True} for s in config.sections],
            "enable_images": True, "max_images": 15, "enable_x_sources": True, "extra_rss_urls": []}


def parse_times(value) -> list[str]:
    if isinstance(value, str):
        value = [v.strip() for v in value.split(",")]
    if not isinstance(value, list) or not 1 <= len(value) <= 3:
        raise ConfigError("每日推送时间须配置1～3个时刻")
    if any(not isinstance(v, str) or not re.fullmatch(r"(?:[01][0-9]|2[0-3]):[0-5][0-9]", v) for v in value):
        raise ConfigError("调度时间须为 HH:MM")
    return sorted(set(value))


def normalize_values(values: dict) -> dict:
    if not isinstance(values, dict):
        raise ConfigError("config_values 须为对象")
    result = dict(values)
    result["schedule_times"] = parse_times(values["schedule_times"])
    for key in ("enable_images", "enable_x_sources"):
        if type(values[key]) is not bool:
            raise ConfigError("开关须为 bool")
    if type(values["max_images"]) is not int or not 0 <= values["max_images"] <= 15:
        raise ConfigError("最多配图数须为0～15")
    topics = values["topics"]
    if not isinstance(topics, list) or len(topics) > 30:
        raise ConfigError("topics 须为板块列表，最多30个")
    names = set()
    for topic in topics:
        if not isinstance(topic, dict) or not isinstance(topic.get("name"), str) or not topic["name"].strip():
            raise ConfigError("板块名称不能为空")
        if topic["name"] in names:
            raise ConfigError("板块名称不能重复")
        names.add(topic["name"])
        if not isinstance(topic.get("keywords"), str) or type(topic.get("enabled")) is not bool:
            raise ConfigError("板块关键词或启用状态无效")
        if type(topic.get("max_items")) is not int or not 1 <= topic["max_items"] <= 10:
            raise ConfigError("板块条数须为1～10")
    urls = values["extra_rss_urls"]
    if not isinstance(urls, list) or len(urls) > 50 or any(not isinstance(u, str) or not http_url(u) for u in urls):
        raise ConfigError("额外 RSS 地址须为HTTP(S)地址列表，最多50个")
    return result


def merge_config(base: Config, values: dict) -> Config:
    from dataclasses import replace
    pool = tuple({s.key: s for section in base.sections for s in section.sources}.values())
    extra = tuple(Source("额外RSS", "rss", u) for u in values["extra_rss_urls"])
    by_name = {s.name: s for s in base.sections}
    sections = []
    if values["topics"]:
        for i, topic in enumerate(values["topics"]):
            if topic["enabled"]:
                original = by_name.get(topic["name"])
                sources = original.sources if original else pool
                sections.append(Section(topic["name"], i, topic["max_items"],
                                        tuple(w.strip() for w in re.split("[,，]", topic["keywords"]) if w.strip("+! ")),
                                        sources + extra))
    else:
        sections = [replace(s, sources=s.sources + extra) for s in base.sections]
    if not values["enable_x_sources"]:
        sections = [replace(s, sources=tuple(x for x in s.sources if not x.is_x)) for s in sections]
    return Config(sections, base.max_candidates, base.per_source_limit)
