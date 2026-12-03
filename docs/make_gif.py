"""把一串截图拼成 GIF：python make_gif.py <帧目录> <输出.gif> [宽度] [每帧毫秒]

用 Pillow 做，帧数不多（几十张），够 README 用。
"""
import glob
import os
import sys

from PIL import Image

src, out = sys.argv[1], sys.argv[2]
width = int(sys.argv[3]) if len(sys.argv) > 3 else 820
duration = int(sys.argv[4]) if len(sys.argv) > 4 else 70

files = sorted(glob.glob(os.path.join(src, "*.png")))
if not files:
    print("no frames:", src)
    sys.exit(1)

frames = []
for f in files:
    im = Image.open(f).convert("RGB")
    h = round(im.height * width / im.width)
    frames.append(im.resize((width, h), Image.LANCZOS))

# 用第一帧算公共调色板，避免每帧颜色乱跳
palette = frames[0].quantize(colors=128, method=Image.MEDIANCUT)
quantized = [im.quantize(palette=palette, dither=Image.FLOYDSTEINBERG) for im in frames]

quantized[0].save(
    out,
    save_all=True,
    append_images=quantized[1:],
    duration=duration,
    loop=0,
    optimize=False,
    disposal=2,
)
print("ok", os.path.basename(out), f"{len(quantized)} frames", f"{duration}ms", f"{os.path.getsize(out) / 1024:.0f} KB")
