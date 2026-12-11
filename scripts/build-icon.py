"""Renders web/icon.svg and cmd/xlt/icon-small.svg into cmd/xlt/icon.ico and the resource that go build puts into the programs.

Needs Microsoft Edge, Pillow and windres (MinGW). Only needed after changing the drawings.
"""
import os, subprocess, tempfile
from PIL import Image

EDGE = os.path.join(os.environ["ProgramFiles(x86)"], "Microsoft", "Edge", "Application", "msedge.exe")
ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
CMD = os.path.join(ROOT, "cmd", "xlt")


def render(svg, size=512):
    with tempfile.TemporaryDirectory(ignore_cleanup_errors=True) as d:
        page, png = os.path.join(d, "icon.html"), os.path.join(d, "icon.png")
        with open(svg, encoding="utf-8") as f:
            drawing = f.read().replace("<svg ", f'<svg style="display:block;width:{size}px;height:{size}px" ', 1)
        with open(page, "w", encoding="utf-8") as f:
            f.write("<!doctype html><style>html,body{margin:0}</style>" + drawing)
        subprocess.run([EDGE, "--headless=new", "--disable-gpu", "--force-device-scale-factor=1", "--default-background-color=00000000",
                        f"--user-data-dir={d}/profile", "--window-size=600,600", f"--screenshot={png}", "file:///" + page.replace("\\", "/")],
                       check=True, capture_output=True, timeout=60)
        return Image.open(png).convert("RGBA").crop((0, 0, size, size))


large, small = render(os.path.join(ROOT, "web", "icon.svg")), render(os.path.join(CMD, "icon-small.svg"))
# Windows scales the 32-pixel image down for the title bar, so that one uses the simpler drawing too.
images = [(small if n <= 32 else large).resize((n, n), Image.LANCZOS) for n in (256, 128, 64, 48, 40, 32, 24, 20, 16)]
images[0].save(os.path.join(CMD, "icon.ico"), append_images=images[1:], sizes=[i.size for i in images])
subprocess.run(["windres", "-O", "coff", "-F", "pe-x86-64", "icon.rc", "icon_windows_amd64.syso"], cwd=CMD, check=True)
