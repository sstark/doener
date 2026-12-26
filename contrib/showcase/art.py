"""Posters, covers and film stills of discs that don't exist, drawn as SVG."""

import random
import subprocess

SANS = "Roboto Condensed, Nimbus Sans Narrow, Liberation Sans, sans-serif"
SERIF = "P052, C059, Liberation Serif, serif"


def svg(w, h, body, defs=""):
    return (f'<svg xmlns="http://www.w3.org/2000/svg" width="{w}" height="{h}" viewBox="0 0 {w} {h}">'
            f"<defs>{defs}</defs>{body}</svg>")


def render(source, path, width=None):
    cmd = ["rsvg-convert", "-o", str(path)] + (["-w", str(width)] if width else [])
    subprocess.run(cmd, input=source.encode(), check=True)


def text(x, y, size, s, fill, font=SANS, anchor="middle", weight="bold", spacing=0, extra=""):
    return (f'<text x="{x}" y="{y}" font-size="{size}" fill="{fill}" font-family="{font}" text-anchor="{anchor}" '
            f'font-weight="{weight}" letter-spacing="{spacing}" {extra}>{s}</text>')


def gradient(name, *stops, horizontal=False):
    end = 'x2="1" y2="0"' if horizontal else 'x2="0" y2="1"'
    inner = "".join(f'<stop offset="{o}" stop-color="{c}"/>' for o, c in stops)
    return f'<linearGradient id="{name}" x1="0" y1="0" {end}>{inner}</linearGradient>'


def ridge(seed, w, base, rough, step=24):
    r = random.Random(seed)
    points = [f"{x},{base - r.uniform(0, rough):.0f}" for x in range(0, w + step, step)]
    return f"M0,2000 L{' L'.join(points)} L{w},2000 Z"


def lighthouse(x, y, s, fill, lamp):
    return (f'<g transform="translate({x},{y}) scale({s})"><path d="M-16,0 L-9,-110 L9,-110 L16,0 Z" fill="{fill}"/>'
            f'<rect x="-13" y="-116" width="26" height="6" fill="{fill}"/><rect x="-7" y="-132" width="14" height="16" fill="{lamp}"/>'
            f'<path d="M-10,-132 L0,-144 L10,-132 Z" fill="{fill}"/></g>')


# "The Cartographer", three times: the poster is what tells the remakes apart.

def cartographer_1962():
    rings = "".join(f'<circle cx="205" cy="300" r="{r}" fill="none" stroke="#f0e2c0" stroke-width="5" stroke-dasharray="{r * 1.7:.0f} {r / 5:.0f}" '
                    f'transform="rotate({r * 3} 205 300)"/>' for r in range(40, 190, 26))
    return svg(400, 600, f'<rect width="400" height="600" fill="#d2401f"/><path d="M0,0 L400,0 L400,90 L0,120 Z" fill="#16130f"/>{rings}'
               '<path d="M205,120 L232,300 L205,480 L178,300 Z" fill="#16130f"/><path d="M205,120 L232,300 L178,300 Z" fill="#f0e2c0"/>'
               + text(30, 66, 44, "1962", "#d2401f", anchor="start")
               + text(26, 528, 34, "THE", "#16130f", anchor="start")
               + text(24, 576, 50, "CARTOGRAPHER", "#f0e2c0", anchor="start"))


def cartographer_1998():
    defs = gradient("sky", (0, "#04101f"), (.5, "#0d4a6b"), (.72, "#e08a3c"), (1, "#1a0d08"))
    rain = random.Random(4)
    streaks = "".join(f'<line x1="{(x := rain.uniform(0, 420)):.0f}" y1="{(y := rain.uniform(0, 460)):.0f}" x2="{x - 7:.0f}" y2="{y + 34:.0f}" stroke="#9fd0e8" stroke-opacity=".25"/>' for _ in range(120))
    return svg(400, 600, '<rect width="400" height="600" fill="url(#sky)"/>'
               f'<path d="{ridge(3, 400, 400, 70)}" fill="#0a2233"/><path d="{ridge(8, 400, 450, 40)}" fill="#050d14"/>'
               '<path d="M200,455 C168,455 160,380 170,330 C173,308 184,302 186,292 C176,270 184,248 200,248 C216,248 224,270 214,292 C216,302 227,308 230,330 C240,380 232,455 200,455 Z" fill="#02060a"/>'
               f'<path d="M168,262 L232,262 L216,256 L212,236 L188,236 L184,256 Z" fill="#02060a"/>{streaks}'
               + text(200, 60, 17, "HE MAPPED EVERYTHING. EXCEPT THE TRUTH.", "#d9e8f0", spacing=1.5)
               + text(200, 518, 24, "THE", "#ffffff", SERIF, spacing=9)
               + text(200, 556, 42, "CARTOGRAPHER", "#ffffff", SERIF, extra='textLength="350" lengthAdjust="spacingAndGlyphs"')
               + text(200, 582, 13, "THIS WINTER", "#e08a3c", spacing=6), defs)


def cartographer_2021():
    defs = gradient("bg", (0, "#1b0b3a"), (1, "#05030f")) + gradient("neon", (0, "#ff4fa3"), (1, "#36e0ff"), horizontal=True)
    r = random.Random(11)
    lines = []
    for i in range(26):
        y, amp = 150 + i * 12, 58 * (1 - abs(i - 12) / 15)
        pts = " ".join(f"{x},{y - max(0, amp * (1 - ((x - 200) / 130) ** 2)) * r.uniform(.45, 1):.0f}" for x in range(40, 361, 10))
        lines.append(f'<polyline points="{pts}" fill="#0c0620" stroke="url(#neon)" stroke-width="2"/>')
    return svg(400, 600, f'<rect width="400" height="600" fill="url(#bg)"/><circle cx="200" cy="140" r="70" fill="#ff4fa3" opacity=".35"/>{"".join(lines)}'
               + text(200, 520, 30, "the cartographer", "#ffffff", weight="normal", spacing=4)
               + text(200, 556, 15, "NOT ALL PLACES WANT TO BE FOUND", "#36e0ff", weight="normal", spacing=1.5), defs)


# "Northern Lines": the album, its live version and one of the same name.

def northern_album():
    defs = gradient("n", (0, "#0b2545"), (.6, "#13707a"), (1, "#8fd694"))
    waves = "".join(f'<path d="M0,{130 + i * 15} C150,{40 + i * 24} 330,{240 + i * 9} 500,{110 + i * 17}" fill="none" stroke="#eaf6e9" stroke-opacity="{.9 - i * .055:.2f}" stroke-width="3"/>' for i in range(15))
    return svg(500, 500, f'<rect width="500" height="500" fill="url(#n)"/>{waves}<rect y="410" width="500" height="90" fill="#071629"/>'
               + text(30, 452, 32, "GLASS HARBOUR", "#ffffff", anchor="start", spacing=5) + text(30, 483, 23, "Northern Lines", "#8fd694", anchor="start", weight="normal", spacing=2), defs)


def northern_live():
    defs = gradient("l", (0, "#2a0a12"), (1, "#0a0205")) + gradient("beam", (0, "#ffd27a"), (1, "#b3123a"))
    beams = "".join(f'<path d="M{70 + i * 90},0 L{10 + i * 90 - 60},400 L{10 + i * 90 + 90},400 Z" fill="url(#beam)" opacity=".38"/>' for i in range(5))
    r = random.Random(2)
    crowd = "".join(f'<circle cx="{x}" cy="{392 + r.uniform(-12, 12):.0f}" r="17" fill="#050102"/><rect x="{x - 21}" y="402" width="42" height="100" rx="14" fill="#050102"/>' for x in range(10, 510, 34))
    return svg(500, 500, f'<rect width="500" height="500" fill="url(#l)"/>{beams}{crowd}'
               + text(250, 175, 118, "LIVE", "#ffffff", spacing=14) + text(250, 225, 27, "GLASS HARBOUR", "#ffffff", spacing=6)
               + text(250, 262, 23, "Northern Lines Tour", "#ffd27a", weight="normal", spacing=2), defs)


def northern_other():
    stripes = "".join(f'<rect x="{60 + i * 44}" y="{90 + i * 18}" width="26" height="{300 - i * 36}" fill="{c}"/>' for i, c in enumerate(
        ["#d8572a", "#d8572a", "#f7b538", "#f7b538", "#780116", "#780116", "#32373b", "#32373b"]))
    return svg(500, 500, f'<rect width="500" height="500" fill="#efe6d5"/>{stripes}' + text(60, 58, 28, "THE SIGNALMEN", "#32373b", anchor="start", spacing=3)
               + text(440, 460, 36, "northern lines", "#d8572a", SERIF, anchor="end"))


def strip():
    """Five frames of the disc in question: black and white, so it is from 1962."""
    w, h, gap = 640, 470, 8
    grey = gradient("s", (0, "#1b1b1b"), (1, "#a8a8a8")) + gradient("d", (0, "#d8d8d8"), (1, "#6a6a6a"))
    light = gradient("b", (0, "#ffffff"), (1, "#777777"), horizontal=True)
    title = (f'<rect width="{w}" height="{h}" fill="#111"/><circle cx="320" cy="235" r="170" fill="none" stroke="#ddd" stroke-width="3"/>'
             '<path d="M320,45 L342,235 L320,425 L298,235 Z" fill="#666"/>'
             + text(320, 222, 34, "THE", "#fff", SERIF, spacing=12) + text(320, 278, 58, "CARTOGRAPHER", "#fff", SERIF, spacing=3))
    coast = (f'<rect width="{w}" height="{h}" fill="url(#s)"/><path d="M178,133 L640,20 L640,190 Z" fill="url(#b)" opacity=".55"/>'
             f'<path d="{ridge(5, w, 380, 45)}" fill="#0c0c0c"/>{lighthouse(170, 372, 1.75, "#e8e8e8", "#ffffff")}')
    grid = "".join(f'<line x1="{x}" y1="70" x2="{x * 1.3 - 96}" y2="470" stroke="#999"/>' for x in range(0, 660, 64)) + "".join(f'<line x1="0" y1="{y}" x2="640" y2="{y}" stroke="#999"/>' for y in range(110, 470, 60))
    chart = (f'<rect width="{w}" height="{h}" fill="#d0d0d0"/>{grid}<path d="M90,330 C160,170 260,300 330,200 S480,120 560,220 S470,410 330,390 S130,440 90,330 Z" fill="#8a8a8a" stroke="#222" stroke-width="4"/>'
             '<path d="M640,470 L450,300 L425,262 L470,285 L640,400 Z" fill="#1a1a1a"/><path d="M430,266 L300,180" stroke="#111" stroke-width="6"/><circle cx="292" cy="250" r="9" fill="#111"/>')
    ship = (f'<rect width="{w}" height="{h}" fill="url(#d)"/><circle cx="480" cy="120" r="46" fill="#fff"/><path d="M170,310 L470,310 L430,368 L215,368 Z" fill="#141414"/>'
            '<path d="M315,310 L315,90 M250,310 L250,140 M385,310 L385,140" stroke="#141414" stroke-width="7"/><path d="M308,105 C230,150 230,240 308,290 Z M324,105 C400,150 400,240 324,290 Z" fill="#333"/>'
            f'<path d="{ridge(9, w, 372, 12, 16)}" fill="#3c3c3c"/>')
    face = (f'<rect width="{w}" height="{h}" fill="#0d0d0d"/><path d="M640,0 L250,0 L330,470 L640,470 Z" fill="#8f8f8f" opacity=".5"/>'
            '<path d="M340,470 L340,400 C250,380 215,290 230,190 C245,90 400,70 430,180 C440,215 436,232 458,275 L434,286 L436,330 C434,360 410,366 394,362 L396,470 Z" fill="#050505" stroke="#ccc" stroke-width="3"/>'
            '<path d="M190,165 L470,150 L430,128 L415,55 L260,62 L250,140 Z" fill="#050505" stroke="#777" stroke-width="2"/>')
    parts = "".join(f'<svg x="{i * (w + gap)}" width="{w}" height="{h}" viewBox="0 0 {w} {h}">{f}</svg>' for i, f in enumerate([title, coast, chart, ship, face]))
    return svg(5 * (w + gap), h, parts, grey + light)


def frame(width, height, x, y, w, h, corner, ring=4):
    """The desktop behind the terminal window, and the border of the window, like in a tiling window manager."""
    defs = ('<linearGradient id="desk" x1="0" y1="0" x2="1" y2="1"><stop offset="0" stop-color="#2d2a4a"/><stop offset=".5" stop-color="#1c2b3f"/><stop offset="1" stop-color="#4a2a33"/></linearGradient>'
            '<radialGradient id="g1"><stop offset="0" stop-color="#957fb8" stop-opacity=".55"/><stop offset="1" stop-color="#957fb8" stop-opacity="0"/></radialGradient>'
            '<radialGradient id="g2"><stop offset="0" stop-color="#ffa066" stop-opacity=".45"/><stop offset="1" stop-color="#ffa066" stop-opacity="0"/></radialGradient>'
            '<filter id="blur" x="-20%" y="-20%" width="140%" height="140%"><feGaussianBlur stdDeviation="22"/></filter>')
    return svg(width, height, f'<rect width="{width}" height="{height}" fill="url(#desk)"/><circle cx="{width * .15}" cy="{height * .1}" r="{height * .75}" fill="url(#g1)"/>'
               f'<circle cx="{width * .9}" cy="{height}" r="{height * .8}" fill="url(#g2)"/>'
               f'<rect x="{x}" y="{y + 16}" width="{w}" height="{h}" rx="{corner}" fill="#000" opacity=".6" filter="url(#blur)"/>'
               f'<rect x="{x - ring}" y="{y - ring}" width="{w + 2 * ring}" height="{h + 2 * ring}" rx="{corner + ring}" fill="#7e9cd8"/>'
               f'<rect x="{x}" y="{y}" width="{w}" height="{h}" rx="{corner}" fill="#1f1f28"/>', defs)


def caption(width, height, s):
    return svg(width, height, text(width / 2, height / 2 + 14, 40, s, "#f2ecd0", "Adwaita Sans, Roboto, DejaVu Sans, sans-serif", weight="500"))
