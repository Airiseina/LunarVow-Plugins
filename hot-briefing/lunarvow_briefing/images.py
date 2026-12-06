from __future__ import annotations

import base64
import io
import logging

from PIL import Image, ImageOps

from .net import Fetcher, NetworkError

LOG = logging.getLogger(__name__)
MAX_BYTES = 300 * 1024


def compress(raw: bytes) -> bytes:
    with Image.open(io.BytesIO(raw)) as original:
        original.seek(0)  # This plugin explicitly produces a compact JPEG preview of GIFs.
        image = ImageOps.exif_transpose(original)
        if image.width < 160 or image.height < 90:
            raise ValueError("略过头像或小图")
        image.thumbnail((1080, 1080), Image.Resampling.LANCZOS)
        if image.mode in {"RGBA", "LA"} or (image.mode == "P" and "transparency" in image.info):
            rgba = image.convert("RGBA")
            background = Image.new("RGB", rgba.size, "white")
            background.paste(rgba, mask=rgba.getchannel("A"))
            image = background
        else:
            image = image.convert("RGB")
        while True:
            output = io.BytesIO()
            image.save(output, "JPEG", quality=82, optimize=True)
            if output.tell() <= MAX_BYTES:
                return output.getvalue()
            image.thumbnail((max(1, int(image.width * .8)), max(1, int(image.height * .8))), Image.Resampling.LANCZOS)


def attach_images(sections: list[dict], fetcher: Fetcher, max_images: int = 15) -> None:
    count = 0
    cache: dict[str, str | None] = {}
    for section in sections:
        for item in section["items"]:
            item["images"] = []
            for url in item.pop("_image_urls", [])[:2]:
                if count >= min(15, max_images):
                    break
                if url not in cache:
                    try:
                        cache[url] = "base64://" + base64.b64encode(compress(fetcher.get(url, limit=12 << 20))).decode("ascii")
                    except (NetworkError, OSError, ValueError, Image.DecompressionBombError):
                        LOG.warning("配图下载或压缩失败，保留新闻文字")
                        cache[url] = None
                if cache[url]:
                    item["images"].append(cache[url])
                    count += 1
