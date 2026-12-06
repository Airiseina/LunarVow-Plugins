from __future__ import annotations

import json
import re
import time
from concurrent.futures import ThreadPoolExecutor, wait
from html import unescape
from html.parser import HTMLParser
from urllib.parse import parse_qsl, urlencode, urlsplit, urlunsplit

from defusedxml import ElementTree as ET
import requests

from .config import Candidate, http_url
from .net import NetworkError, session_for


SOURCE_TEST_BUDGET = 9.0  # Leave room for HTTP/SQLite handling below the Bot's 15s deadline.


class SourceTimeout(NetworkError):
    pass


class TextParser(HTMLParser):
    def __init__(self):
        super().__init__(convert_charrefs=True)
        self.parts, self.hidden = [], 0

    def handle_starttag(self, tag, attrs):
        if tag in {"script", "style", "noscript"}:
            self.hidden += 1

    def handle_endtag(self, tag):
        if tag in {"script", "style", "noscript"}:
            self.hidden = max(0, self.hidden - 1)

    def handle_data(self, data):
        if not self.hidden:
            self.parts.append(data)


def plain(value):
    parser = TextParser()
    parser.feed(str(value))
    return re.sub(r"\s+", " ", unescape(" ".join(parser.parts))).strip()


def fetch(url, *, limit=2 << 20, timeout=8, prefix=False, headers=None, proxy=""):
    started = time.monotonic()
    try:
        with session_for(url, proxy) as session:
            with session.get(url, headers=headers, timeout=timeout, stream=True) as response:
                if response.status_code != 200:
                    raise NetworkError(f"HTTP {response.status_code}")
                body = bytearray()
                for chunk in response.iter_content(8192):
                    if time.monotonic() - started > timeout:
                        raise SourceTimeout("读取超时")
                    if len(body) + len(chunk) > limit:
                        if prefix:
                            body.extend(chunk[:limit - len(body)])
                            break
                        raise NetworkError("信源响应超过2 MiB上限")
                    body.extend(chunk)
                return bytes(body)
    except requests.Timeout:
        raise SourceTimeout("信源超时") from None
    except requests.RequestException:
        raise NetworkError("信源连接失败") from None


def parse_rss(raw, source):
    root = ET.fromstring(raw)
    def local(tag):
        return tag.rsplit("}", 1)[-1]
    rows = []
    for entry in root.iter():
        if local(entry.tag) not in {"item", "entry"}:
            continue
        fields = {}
        url = ""
        for child in entry:
            name = local(child.tag)
            if name == "link":
                href = child.attrib.get("href") or (child.text or "").strip()
                if child.attrib.get("rel", "alternate") == "alternate" and http_url(href):
                    url = href
            fields[name] = "".join(child.itertext())
        title = plain(fields.get("title", ""))
        if title and http_url(url):
            rows.append(Candidate(title[:400], url, source["name"], plain(fields.get("description") or fields.get("summary") or fields.get("content", ""))[:2000], hints=[source.get("topic_hint", "")]))
    return rows[:30]


def parse_hot(raw, source):
    data = json.loads(raw)
    for _ in range(5):
        if isinstance(data, list):
            break
        if not isinstance(data, dict):
            return []
        data = next((data[k] for k in ("items", "results", "data") if isinstance(data.get(k), (list, dict))), [])
    if not isinstance(data, list):
        return []
    result = []
    for item in data[:50]:
        if not isinstance(item, dict):
            continue
        url = item.get("url") or item.get("mobileUrl") or item.get("link")
        if not isinstance(item.get("title"), str) or not http_url(url):
            continue
        snippet = plain(item.get("description") or item.get("desc") or item.get("snippet") or "")
        rank = item.get("hot", item.get("rank"))
        if isinstance(rank, (int, float, str)):
            snippet += " 热度/排名：" + str(rank)[:80]
        result.append(Candidate(plain(item["title"])[:400], url, source["name"], snippet[:2000], hints=[source.get("topic_hint", "")]))
    return result[:30]


def read_source(source, settings, *, timeout=8):
    try:
        raw = fetch(source["url"], proxy=settings.proxy, timeout=timeout)
        rows = parse_rss(raw, source) if source["kind"] == "rss" else parse_hot(raw, source)
        return rows, f"{len(rows)} 条"
    except SourceTimeout:
        return [], "超时"
    except Exception:
        return [], "抓取或解析失败"


def search(topic, settings):
    parsed = urlsplit(settings.search_url)
    query = parse_qsl(parsed.query, keep_blank_values=True) + [("q", topic), ("count", "10"), ("freshness", "pd")]
    url = urlunsplit((parsed.scheme, parsed.netloc, parsed.path, urlencode(query), ""))
    headers = {"X-Subscription-Token": settings.search_key} if settings.search_provider == "brave" else {"Authorization": "Bearer " + settings.search_key}
    try:
        data = json.loads(fetch(url, headers=headers, proxy=settings.proxy))
        if isinstance(data, dict) and isinstance(data.get("web"), dict):
            data = data["web"]
        return parse_hot(json.dumps(data), {"name": "网页搜索", "topic_hint": topic})
    except Exception:
        return []


def collect(values, settings):
    sources = [s for s in values["sources"] if s["enabled"]]
    with ThreadPoolExecutor(max_workers=4) as pool:
        groups = list(pool.map(lambda s: read_source(s, settings)[0], sources))
        if settings.search_url:
            groups += list(pool.map(lambda t: search(t, settings), values["topics"][:6]))
    # Round robin prevents the first feed from exhausting the model input budget.
    result = []
    for i in range(30):
        for group in groups:
            if i < len(group) and len(result) < 80:
                result.append(group[i])
    return result


def enrich(candidate, settings):
    try:
        raw = fetch(candidate.url, limit=256 << 10, prefix=True, proxy=settings.proxy)
        candidate.body = plain(raw.decode("utf-8", errors="replace"))[:1200]
    except Exception:
        pass
    return candidate


def test_sources(values, settings):
    sources = [s for s in values["sources"] if s["enabled"]]
    deadline = time.monotonic() + SOURCE_TEST_BUDGET
    def probe(source):
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            return [], "超时"
        return read_source(source, settings, timeout=min(8, remaining))

    pool = ThreadPoolExecutor(max_workers=4)
    futures = [pool.submit(probe, source) for source in sources]
    try:
        done, _ = wait(futures, timeout=max(0, deadline - time.monotonic()))
        statuses = []
        for future in futures:
            if future not in done:
                future.cancel()
                statuses.append("超时")
            else:
                try:
                    statuses.append(future.result()[1])
                except Exception:
                    statuses.append("抓取或解析失败")
    finally:
        # The context manager would wait for all queued/running probes and exceed the deadline.
        # Cancel queued tasks; at most four in-flight reads retain their bounded network timeout.
        pool.shutdown(wait=False, cancel_futures=True)
    parts = [f"{i+1}. {s['name'][:60]}：{status}" for i, (s, status) in enumerate(zip(sources, statuses))]
    return "信源检测完成：" + ("；".join(parts) if parts else "没有启用的信源")
