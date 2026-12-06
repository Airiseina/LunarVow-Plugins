def manifest(settings):
    return {"plugin_id": settings.plugin_id, "name": "云端轻量资讯简报", "version": "2.0.0",
            "description": "独立RSS/Atom、热榜JSON、可选搜索与远程模型中文简报，SQLite确认送达去重",
            "repo_url": "", "capabilities": ["push_forward"], "config_schema": {
                "schedule_times": {"type": "list", "item_type": "time", "title": "每日推送时间（北京时间）", "hint": "1～3个 HH:MM 时刻", "default": ["08:30"]},
                "topics": {"type": "list", "item_type": "string", "title": "关注主题关键词", "default": ["AI 进展", "科技热点", "游戏资讯"]},
                "max_items": {"type": "int", "title": "单次最多条目数", "min": 3, "max": 30, "default": 10},
                "sources": {"type": "list", "item_type": "object", "title": "自定义信源列表", "default": [
                    {"name": "OpenAI", "kind": "rss", "url": "https://openai.com/news/rss.xml", "topic_hint": "AI 进展", "enabled": True},
                    {"name": "Hacker News", "kind": "rss", "url": "https://hnrss.org/frontpage", "topic_hint": "科技热点", "enabled": True}],
                    "items": {"name": {"type": "string", "title": "信源名称", "default": "RSS"},
                              "kind": {"type": "select", "title": "信源类型", "options": ["rss", "hot_json"], "default": "rss"},
                              "url": {"type": "string", "title": "HTTP(S)地址", "default": ""},
                              "topic_hint": {"type": "string", "title": "主题提示", "default": ""},
                              "enabled": {"type": "bool", "title": "启用信源", "default": True}}},
                "fetch_article": {"type": "bool", "title": "抓取原文摘要", "default": True},
                "llm_model": {"type": "string", "title": "总结模型名称", "hint": "留空使用 LLM_MODEL 环境变量", "default": ""}},
            "actions": [{"id": "run_now", "label": "立即生成并推送", "description": "立即采集所有启用信源与主题并推送一期简报"},
                        {"id": "test_sources", "label": "检测信源连通性", "description": "探测所有已启用信源是否可正常抓取并回报结果"}]}
