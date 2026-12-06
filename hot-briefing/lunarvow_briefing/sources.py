from __future__ import annotations

import calendar
import json
import logging
import re
import time
from concurrent.futures import ThreadPoolExecutor
from urllib.parse import urlencode, urljoin, urlsplit, urlunsplit

import feedparser
from bs4 import BeautifulSoup

from .config import Candidate, Config, Source, http_url
from .net import Fetcher, NetworkError
from .state import State

LOG = logging.getLogger(__name__)


def text(html: str) -> str:
    return BeautifulSoup(html, "html.parser").get_text(" ", strip=True)


def usable_image_url(value: str, base: str) -> str:
    url = urljoin(base, value)
    if not http_url(url):
        return ""
    path = urlsplit(url).path.casefold()
    if re.search(r"/(?:avatars?|icons?|profile_images|emoji)/|favicon|tracking|pixel|sprite", path) or path.endswith((".svg", ".ico")):
        return ""
    return url


def html_images(html: str, base: str) -> list[str]:
    soup = BeautifulSoup(html, "html.parser")
    result = []
    for meta in soup.select('meta[property="og:image"],meta[name="twitter:image"]'):
        if url := usable_image_url(str(meta.get("content", "")), base):
            result.append(url)
    body = soup.select_one("article,main,[role=main]") or soup
    for img in body.find_all("img"):
        dimensions = [re.match(r"\d+", str(img.get(k, ""))) for k in ("width", "height")]
        if any(d and int(d[0]) < 100 for d in dimensions):
            continue
        src = img.get("data-src") or img.get("src") or ""
        if img.get("srcset"):
            src = str(img["srcset"]).split(",")[-1].strip().split(" ")[0]
        if url := usable_image_url(str(src), base):
            result.append(url)
    return list(dict.fromkeys(result))[:6]


def enrich(candidate: Candidate, fetcher: Fetcher) -> Candidate:
    try:
        raw = fetcher.get(candidate.url, timeout=6)
        soup = BeautifulSoup(raw, "html.parser")
        html = str(soup)
        for node in soup.select("script,style,nav,footer,form,iframe,svg"):
            node.decompose()
        body = soup.select_one("article,main,[role=main]") or soup.body or soup
        candidate.body = body.get_text("\n", strip=True)[:5000] or candidate.snippet
        candidate.images = list(dict.fromkeys(candidate.images + html_images(html, candidate.url)))[:6]
    except (NetworkError, ValueError):
        LOG.warning("正文抓取失败，保留原摘录：%s", candidate.id)
        candidate.body = candidate.snippet
    return candidate


class Collector:
    def __init__(self, fetcher: Fetcher, newsnow_url: str):
        self.fetcher = fetcher
        self.newsnow_url = newsnow_url

    def fetch(self, source: Source, limit: int) -> list[Candidate]:
        try:
            if source.kind == "rss":
                parsed = feedparser.parse(self.fetcher.get(source.address, limit=4 << 20, timeout=12))
                if not parsed.entries and parsed.get("bozo"):
                    raise ValueError("RSS 格式无效")
                result = []
                for entry in parsed.entries[:limit]:
                    link = entry.get("link", "")
                    if not isinstance(link, str) or not link:
                        continue
                    url = urljoin(source.address, link)
                    if not http_url(url) or not entry.get("title"):
                        continue
                    published = entry.get("published_parsed") or entry.get("updated_parsed")
                    if published and source.max_age_hours > 0 and time.time() - calendar.timegm(published) > source.max_age_hours * 3600:
                        continue
                    html = "\n".join(c.get("value", "") for c in entry.get("content", [])) or entry.get("summary", "")
                    images = html_images(html, url)
                    for media in entry.get("media_content", []) + entry.get("media_thumbnail", []) + entry.get("enclosures", []):
                        raw = media.get("url") or media.get("href", "")
                        if media.get("type", "image/").startswith("image/") and (image := usable_image_url(raw, url)):
                            images.append(image)
                    result.append(Candidate(text(entry.title), url, source.name, text(html)[:1400],
                                            list(dict.fromkeys(images))[:6], source.first_party,
                                            published_at=str(entry.get("published") or entry.get("updated") or "")))
                return result
            parsed = urlsplit(self.newsnow_url)
            query = (parsed.query + "&" if parsed.query else "") + urlencode({"id": source.address, "latest": ""})
            url = urlunsplit((parsed.scheme, parsed.netloc, parsed.path, query, ""))
            data = json.loads(self.fetcher.get(url, limit=4 << 20, timeout=12))
            if data.get("status") not in {"success", "cache"}:
                raise ValueError("热榜接口不可用")
            result = []
            for item in data.get("items", [])[:limit]:
                if not isinstance(item, dict):
                    continue
                url = item.get("url") or item.get("mobileUrl", "")
                if not isinstance(url, str) or not http_url(url) or not isinstance(item.get("title"), str):
                    continue
                result.append(Candidate(text(item["title"]), url, source.name,
                                        text(str(item.get("description") or item.get("desc") or ""))[:1400],
                                        first_party=source.first_party))
            return result
        except (NetworkError, ValueError, TypeError, AttributeError) as exc:
            reason = str(exc) if isinstance(exc, (NetworkError, ValueError)) else type(exc).__name__
            LOG.warning("%s信源失败，本轮跳过：%s（%s）", "X " if source.is_x else "", source.name, reason[:120])
            return []

    def collect(self, config: Config, state: State) -> list[Candidate]:
        unique: dict[str, Source] = {}
        for section in config.sections:
            for source in section.sources:
                unique.setdefault(source.key, source)
        work = []
        for key, source in unique.items():
            if source.is_x and not state.reserve_x_poll(key):
                LOG.warning("X 信源已达24小时两次抓取额度，跳过：%s", source.name)
            else:
                work.append(source)
        with ThreadPoolExecutor(max_workers=4) as pool:
            rows = list(pool.map(lambda s: self.fetch(s, config.per_source_limit), work))
        result = []
        # Deterministic section order also keeps candidate limits from starving priority sections.
        fetched = {source.key: candidates for source, candidates in zip(work, rows)}
        for section in config.sections:
            for source in section.sources:
                for original in fetched.get(source.key, []):
                    if section.matches(original.title + " " + original.snippet):
                        result.append(Candidate(original.title, original.url, original.source,
                                                original.snippet, list(original.images), original.first_party,
                                                [section.name], published_at=original.published_at))
        return result
