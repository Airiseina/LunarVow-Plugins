from __future__ import annotations

import hashlib
import json
import re
import sqlite3
import time
from threading import RLock
from functools import wraps
import unicodedata
from pathlib import Path
from urllib.parse import parse_qsl, urlencode, urlsplit

from .config import Candidate

RETENTION = 72 * 3600


def normalize_url(url: str) -> str:
    parsed = urlsplit(url)
    host = (parsed.hostname or "").lower()
    if parsed.port and parsed.port not in {80, 443}:
        host += f":{parsed.port}"
    query = sorted((k, v) for k, v in parse_qsl(parsed.query, keep_blank_values=True)
                   if not k.casefold().startswith("utm_") and k.casefold() not in {"fbclid", "gclid", "spm", "ref"})
    return host + (parsed.path.rstrip("/") or "/") + ("?" + urlencode(query) if query else "")


def normalize_title(title: str) -> str:
    return re.sub(r"\s+", " ", unicodedata.normalize("NFKC", title).casefold()).strip(" !！?？。")


def fingerprints(candidate: Candidate) -> list[str]:
    return [kind + ":" + hashlib.sha256(value.encode()).hexdigest()
            for kind, value in [("url", normalize_url(candidate.url)), ("title", normalize_title(candidate.title))]]


def serialized(fn):
    @wraps(fn)
    def wrapped(self, *args, **kwargs):
        with self.lock:
            return fn(self, *args, **kwargs)
    return wrapped


class State:
    def __init__(self, path: Path | str):
        if str(path) != ":memory:":
            Path(path).parent.mkdir(parents=True, exist_ok=True)
        self.lock = RLock()
        self.db = sqlite3.connect(str(path), check_same_thread=False)
        self.db.execute("PRAGMA busy_timeout=5000")
        self.db.execute("PRAGMA journal_mode=WAL")
        self.db.executescript("""
            CREATE TABLE IF NOT EXISTS remote_config(id INTEGER PRIMARY KEY CHECK(id=1), version INTEGER, enabled INTEGER, config_values TEXT);
            CREATE TABLE IF NOT EXISTS commands(id TEXT PRIMARY KEY, state TEXT, result TEXT, acknowledged INTEGER DEFAULT 0);
            CREATE TABLE IF NOT EXISTS seen(fingerprint TEXT PRIMARY KEY, sent_at REAL NOT NULL);
            CREATE TABLE IF NOT EXISTS accepted(key TEXT PRIMARY KEY, run_id INTEGER, fingerprints TEXT, created_at REAL, confirmed INTEGER NOT NULL DEFAULT 0);
            CREATE TABLE IF NOT EXISTS x_polls(source TEXT, polled_at REAL NOT NULL);
            CREATE INDEX IF NOT EXISTS x_polls_source ON x_polls(source, polled_at);
        """)

        columns = {row[1] for row in self.db.execute("PRAGMA table_info(commands)")}
        if "ack_on_complete" not in columns:
            with self.db:
                self.db.execute("ALTER TABLE commands ADD COLUMN ack_on_complete INTEGER NOT NULL DEFAULT 0")
        with self.db:
            self.db.execute("UPDATE commands SET state='failed', result='插件在任务期间重启；请创建新命令重试' WHERE state='running'")

    @serialized
    def close(self):
        self.db.close()

    @serialized
    def prune(self, now: float | None = None):
        now = time.time() if now is None else now
        with self.db:
            for table, column in [("seen", "sent_at"), ("accepted", "created_at"), ("x_polls", "polled_at")]:
                self.db.execute(f"DELETE FROM {table} WHERE {column}<?", (now - RETENTION,))

    @serialized
    def unseen(self, candidates: list[Candidate]) -> list[Candidate]:
        self.prune()
        known = {row[0] for row in self.db.execute("SELECT fingerprint FROM seen")}
        by_url: dict[str, Candidate] = {}
        for candidate in candidates:
            if known.intersection(fingerprints(candidate)):
                continue
            key = normalize_url(candidate.url)
            if previous := by_url.get(key):
                previous.hints = list(dict.fromkeys(previous.hints + candidate.hints))
                previous.images = list(dict.fromkeys(previous.images + candidate.images))
                previous.first_party |= candidate.first_party
                previous.published_at = previous.published_at or candidate.published_at
                previous.snippet = max((previous.snippet, candidate.snippet), key=len)
                previous.source = " / ".join(dict.fromkeys(previous.source.split(" / ") + candidate.source.split(" / ")))
                continue
            by_url[key] = candidate
        result = list(by_url.values())
        for i, candidate in enumerate(result):
            candidate.id = f"c{i + 1}"
        return result

    @serialized
    def reserve_x_poll(self, key: str, now: float | None = None) -> bool:
        # Reserve before IO. Failed X requests also consume the budget; no retry storm.
        now = time.time() if now is None else now
        with self.db:
            self.db.execute("BEGIN IMMEDIATE")
            count = self.db.execute("SELECT count(*) FROM x_polls WHERE source=? AND polled_at>?",
                                    (key, now - 24 * 3600)).fetchone()[0]
            if count >= 2:
                return False
            self.db.execute("INSERT INTO x_polls VALUES(?,?)", (key, now))
        return True

    @serialized
    def accept(self, key: str, run_id: int, keys: list[str]):
        with self.db:
            self.db.execute("INSERT OR IGNORE INTO accepted(key,run_id,fingerprints,created_at) VALUES(?,?,?,?)",
                            (key, run_id, json.dumps(keys), time.time()))

    @serialized
    def pending(self) -> list[tuple[str, int, list[str]]]:
        return [(key, run, json.loads(keys)) for key, run, keys in
                self.db.execute("SELECT key,run_id,fingerprints FROM accepted WHERE confirmed=0")]

    @serialized
    def was_confirmed(self, key: str) -> bool:
        return bool(self.db.execute("SELECT 1 FROM accepted WHERE key=? AND confirmed=1", (key,)).fetchone())

    @serialized
    def settle(self, key: str, keys: list[str], confirmed: bool, sent_at: float | None = None):
        with self.db:
            if confirmed:
                self.db.executemany("INSERT OR REPLACE INTO seen VALUES(?,?)", [(k, sent_at or time.time()) for k in keys])
                self.db.execute("UPDATE accepted SET confirmed=1 WHERE key=?", (key,))
            else:
                self.db.execute("DELETE FROM accepted WHERE key=?", (key,))

    @serialized
    def remote_config(self):
        row = self.db.execute("SELECT version,enabled,config_values FROM remote_config WHERE id=1").fetchone()
        return {"config_version": row[0], "enabled": bool(row[1]), "config_values": json.loads(row[2])} if row else None

    @serialized
    def save_config(self, version, enabled, values):
        with self.db:
            self.db.execute("INSERT OR REPLACE INTO remote_config VALUES(1,?,?,?)", (version, int(enabled), json.dumps(values, ensure_ascii=False)))

    @serialized
    def claim_command(self, cid, *, ack_on_complete=False):
        with self.db:
            claimed = self.db.execute(
                "INSERT OR IGNORE INTO commands(id,state,result,acknowledged,ack_on_complete) VALUES(?,'running','',?,?)",
                (str(cid), int(ack_on_complete), int(ack_on_complete))).rowcount == 1
            if ack_on_complete and not claimed:
                self.db.execute("UPDATE commands SET ack_on_complete=1,acknowledged=1 WHERE id=?", (str(cid),))
            return claimed

    @serialized
    def command(self, cid):
        row = self.db.execute("SELECT state,result FROM commands WHERE id=?", (str(cid),)).fetchone()
        return {"state": row[0], "result": row[1]} if row else None

    @serialized
    def complete_command(self, cid, state, result):
        with self.db:
            self.db.execute("UPDATE commands SET state=?,result=?,acknowledged=ack_on_complete WHERE id=?", (state, result, str(cid)))

    @serialized
    def command_outbox(self):
        return [(cid, {"state": state, "result": result}) for cid, state, result in self.db.execute(
            "SELECT id,state,result FROM commands WHERE acknowledged=0 AND state!='running'")]

    @serialized
    def ack_command(self, cid):
        with self.db:
            self.db.execute("UPDATE commands SET acknowledged=1 WHERE id=?", (str(cid),))
