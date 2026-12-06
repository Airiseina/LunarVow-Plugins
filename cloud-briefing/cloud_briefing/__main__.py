from __future__ import annotations

import logging
import signal
from datetime import datetime
from pathlib import Path
from threading import Thread

from dotenv import load_dotenv

from .client import LunarVow, PushError
from .config import Settings, normalize_values
from .manifest import manifest
from .pipeline import run
from .runtime import Runtime
from .server import create_server
from .sources import test_sources
from .state import State


def create_runtime(settings, state):
    client = None if settings.mode == "http" and not settings.plugin_token else LunarVow(settings)
    def action(action_id, values, payload, scheduled, clock):
        if action_id == "test_sources":
            return test_sources(values, settings)
        now = datetime.fromisoformat(payload["scheduled_at"]) if scheduled and payload.get("scheduled_at") else None
        result = run(values, settings, state, scheduled=scheduled, clock=clock, now=now, can_push=runtime.is_enabled)
        if result is None:
            return "本轮没有可推送的新条目或插件已停用"
        return f"已提交 {result['item_count']} 条新闻，run_id={result['_receipt']['run_id']}（送达状态待核对）"
    runtime = Runtime(client, state, manifest(settings), normalize_values, action)
    return runtime


def main():
    load_dotenv(Path(__file__).resolve().parent.parent / ".env", override=False)
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s")
    state = runtime = server = thread = None
    try:
        settings = Settings.from_env()
        state = State(Path(__file__).resolve().parent.parent / "data/cloud_briefing.sqlite3")
        runtime = create_runtime(settings, state)
        if settings.mode == "http":
            server = create_server(runtime, settings)
            thread = Thread(target=server.serve_forever, daemon=True)
            thread.start()
            logging.info("HTTP控制面已启动，端口 %s", settings.server_port)
        signal.signal(signal.SIGTERM, lambda *_: runtime.stop.set())
        runtime.serve()
    except KeyboardInterrupt:
        logging.info("插件已停止")
    except PushError:
        logging.error("出站连接配置无效；请配置 LUNARVOW_BASE_URL、LUNARVOW_PLUGIN_ID 与 LUNARVOW_PLUGIN_TOKEN")
        return 1
    except Exception:
        logging.error("插件启动或运行失败，请检查配置及服务连接")
        return 1
    finally:
        if server:
            server.shutdown()
            server.server_close()
            thread.join()
        if runtime:
            runtime.close()
            if runtime.client is not None:
                runtime.client.close()
        if state:
            state.close()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
