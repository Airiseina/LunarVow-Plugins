from __future__ import annotations

import argparse
import logging
import signal
import os
from datetime import datetime
from pathlib import Path

from dotenv import load_dotenv

from .client import LunarVow, PushError
from .config import Settings, http_url, load_config, parse_times, normalize_values
from .llm import LLMError
from .manifest import manifest
from .pipeline import run
from .runtime import Runtime, next_run
from .state import State

ROOT = Path(__file__).resolve().parent.parent
LOG = logging.getLogger(__name__)
schedule_times = parse_times


def main(argv=None):
    parser = argparse.ArgumentParser(description="LunarVow 外部热点简报 v2")
    parser.add_argument("--config", type=Path, default=ROOT / "config/sections.yaml")
    parser.add_argument("--env-file", type=Path, default=ROOT / ".env")
    parser.add_argument("--data-dir", type=Path, default=ROOT / "data")
    parser.add_argument("--output", type=Path)
    for name in ("once", "scheduled", "dry-run", "mock"):
        parser.add_argument("--" + name, action="store_true")
    args = parser.parse_args(argv)
    if args.mock and not args.dry_run:
        parser.error("--mock 须与 --dry-run 一起使用")
    if args.scheduled and not (args.once or args.dry_run):
        parser.error("外部调度请使用 --once --scheduled")
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s")
    state = cloud = runtime = None
    try:
        if not args.mock:
            load_dotenv(args.env_file, override=False)
        config = load_config(args.config, {} if args.mock else dict(os.environ))
        state = State(args.data_dir / "briefing.sqlite3")
        output = args.output or args.data_dir / "previews"
        if args.mock:
            from .demo import demo
            with demo(config) as (mock_config, settings):
                return 0 if run(mock_config, settings, state, output, dry_run=True, scheduled=args.scheduled) else 1
        settings = Settings.from_env()
        if not http_url(settings.llm_url) or not settings.llm_model or not settings.llm_key:
            raise ValueError("请配置远程 LLM_BASE_URL、LLM_MODEL 与 LLM_API_KEY")
        if args.once or args.dry_run:
            run(config, settings, state, output, dry_run=args.dry_run, scheduled=args.scheduled)
            return 0
        cloud = LunarVow(settings)
        def action(action_id, values, payload, scheduled, clock):
            if action_id == "reconcile_now":
                control = LunarVow(settings)
                try:
                    return f"送达核对完成，更新 {control.reconcile(state)} 条回执"
                finally:
                    control.close()
            result = run(load_config(args.config), settings, state, output, dry_run=False,
                         scheduled=scheduled, clock=clock, dynamic=values, registered=True, can_push=runtime.is_enabled,
                         now=datetime.fromisoformat(payload["scheduled_at"]) if payload.get("scheduled_at") else None)
            if not result:
                return "本轮没有可推送的新条目或插件已停用"
            return f"已提交 {result['item_count']} 条新闻，run_id={result['_receipt']['run_id']}（送达状态待核对）"
        runtime = Runtime(cloud, state, manifest(settings, config), normalize_values, action)
        signal.signal(signal.SIGTERM, lambda *_: runtime.stop.set())
        runtime.serve()
    except KeyboardInterrupt:
        LOG.info("插件已停止")
    except (ValueError, OSError, PushError, LLMError):
        LOG.error("插件未完成，请检查配置与服务连接")
        return 1
    finally:
        if runtime:
            runtime.close()
        if cloud:
            cloud.close()
        if state:
            state.close()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
