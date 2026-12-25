#!/usr/bin/env python3
"""Draws the .ico files in this folder from the colored Pillars logo.

Needs Pillow and Playwright with Chromium. Run it again only when the logo or a
sign changes: python3 apps/windows/icons.py
"""
import io, pathlib, re

from PIL import Image
from playwright.sync_api import sync_playwright

here = pathlib.Path(__file__).parent
logo = {name: (here.parent / "macos" / f"{name}.svg").read_text() for name in ("Pillars", "Pillars-small")}
SIZES = (16, 20, 24, 32, 40, 48)  # a small icon at 100 to 300 % display scale

# A sign sits in the lower right corner, on a dark ring that separates it from the logo.
def sign(color, shape):
    return f'<circle cx="720" cy="720" r="236" fill="#0b1030"/><circle cx="720" cy="720" r="196" fill="{color}"/>{shape}'

stroke = 'fill="none" stroke="#fff" stroke-width="70" stroke-linecap="round"'
signs = {
    "connected": "",
    "watching": sign("#1f9d55", '<path fill="#fff" d="M720 570L758 682L870 720L758 758L720 870L682 758L570 720L682 682Z"/>'),
    "connecting": sign("#6b7390", "".join(f'<circle cx="{x}" cy="720" r="38" fill="#fff"/>' for x in (610, 720, 830))),
    "off": "",
    "new": sign("#2f7df6", f'<path {stroke} d="M720 620V820M620 720H820"/>'),
    "problem": sign("#e5484d", f'<path {stroke} d="M720 610V730M720 826V827"/>'),
}

def draw(page, size, state):
    svg = logo["Pillars-small" if size <= 48 else "Pillars"]
    # Unlike a Mac icon, a Windows icon fills its square.
    svg = re.sub(r'width="\d+" height="\d+" viewBox="[^"]*"', f'width="{size}" height="{size}" viewBox="100 100 824 824" style="display:block"', svg, count=1)
    if state == "off":
        svg = svg.replace("<rect ", '<g opacity=".6" style="filter:grayscale(1)"><rect ', 1).replace("</svg>", "</g></svg>")
    svg = svg.replace("</svg>", signs[state] + "</svg>")
    page.set_content(f'<body style="margin:0;background:transparent">{svg}')
    return Image.open(io.BytesIO(page.screenshot(omit_background=True, clip={"x": 0, "y": 0, "width": size, "height": size}))).convert("RGBA")

def save(name, images):
    images[-1].save(here / f"{name}.ico", sizes=[image.size for image in images], append_images=images[:-1])

with sync_playwright() as play:
    page = play.chromium.launch().new_page()
    save("Pillars", [draw(page, size, "connected") for size in (*SIZES, 64, 128, 256)])
    for state in signs:
        save(state, [draw(page, size, state) for size in SIZES])
