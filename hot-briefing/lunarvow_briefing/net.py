from __future__ import annotations

import os
import time
from urllib.parse import urlsplit, urlunsplit

import requests
from requests.utils import should_bypass_proxies


class NetworkError(RuntimeError):
    pass


def endpoint(base: str, path: str) -> str:
    parsed = urlsplit(base)
    return urlunsplit((parsed.scheme, parsed.netloc, parsed.path.rstrip("/") + "/" + path.lstrip("/"), parsed.query, ""))


def session_for(url: str, proxy: str = "") -> requests.Session:
    session = requests.Session()
    session.trust_env = False
    session.headers["User-Agent"] = "LunarVowLocalBriefing/1.0"
    bypass = "localhost,127.0.0.1,::1,rsshub,newsnow," + os.getenv("NO_PROXY", os.getenv("no_proxy", ""))
    if proxy and not should_bypass_proxies(url, no_proxy=bypass):
        session.proxies.update(http=proxy, https=proxy)
    return session


class Fetcher:
    def __init__(self, proxy: str = ""):
        self.proxy = proxy

    def get(self, url: str, limit: int = 2 << 20, timeout: float = 6) -> bytes:
        started = time.monotonic()
        try:
            with session_for(url, self.proxy) as session:
                with session.get(url, timeout=timeout, stream=True) as response:
                    if response.status_code != 200:
                        raise NetworkError(f"HTTP {response.status_code}")
                    body = bytearray()
                    for part in response.iter_content(64 * 1024):
                        if time.monotonic() - started > timeout:
                            raise NetworkError("读取超时")
                        body.extend(part)
                        if len(body) > limit:
                            raise NetworkError("响应超过大小上限")
                    return bytes(body)
        except requests.RequestException as exc:
            # Requests exception strings may include signed URLs or proxy passwords.
            raise NetworkError(type(exc).__name__) from None
