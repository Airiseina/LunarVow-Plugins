"""LunarVow v2 SchemaForm-compatible manifest."""
from .config import default_values


def manifest(settings, config):
    defaults = default_values(config, settings)
    schema = {
        "schedule_times": {"type": "list", "item_type": "time", "title": "每日推送时间（北京时间）",
                           "hint": "支持 1～3 个 HH:MM 时刻", "default": defaults["schedule_times"]},
        "topics": {"type": "list", "item_type": "object", "title": "关注板块与主题规则",
                   "hint": "为空时回退使用本地 config/sections.yaml；填写后按此处板块规则覆盖关键词与条数",
                   "default": defaults["topics"], "items": {
                       "name": {"type": "string", "title": "板块名称", "default": "要闻"},
                       "keywords": {"type": "string", "title": "关键词规则（逗号分隔，支持 +必含 / !排除）", "default": ""},
                       "max_items": {"type": "int", "title": "最多条数", "min": 1, "max": 10, "default": 4},
                       "enabled": {"type": "bool", "title": "启用板块", "default": True}}},
        "enable_images": {"type": "bool", "title": "附带新闻配图", "default": True},
        "max_images": {"type": "int", "title": "单期最多配图数", "min": 0, "max": 15, "default": 15},
        "enable_x_sources": {"type": "bool", "title": "启用 X List 信源", "default": True},
        "extra_rss_urls": {"type": "list", "item_type": "string", "title": "额外 RSS/Atom 订阅地址", "default": []}}
    return {"plugin_id": settings.plugin_id, "name": "本地多源热点简报", "version": "2.0.0",
            "description": "TrendRadar/NewsNow + RSS/Atom + 可选 X List 两段式图文热点简报",
            "repo_url": "", "capabilities": ["push_forward"], "config_schema": schema,
            "actions": [{"id": "run_now", "label": "立即抓取并推送", "description": "立即采集最新信源、总结并推送一期手动简报"},
                        {"id": "reconcile_now", "label": "核对送达状态", "description": "立即同步最近推送的送达回执并更新去重指纹"}]}
