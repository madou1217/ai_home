"""Pure GTK4/GSK 24×24 vector glyph renderer for Paste Lumen V15.

All SVG vector paths are extracted verbatim from `docs/design/v15/paste-lumen-v15.html`
(`paths`, `v14Type`, `v14Shapes`, `v14Lang`, V11/V12/V15). Zero pycairo dependency;
renders crisply at any HiDPI scale via `Gsk.Path.parse`, `Gsk.PathBuilder`, and `Pango.Layout`.
"""

from __future__ import annotations

import re
from typing import Optional

from gi.repository import Graphene, Gsk, Pango

from ..capabilities import Gtk
from .identity import ContentIdentity, V15ContentIdentityRegistry
from .tokens import ColorRGBA, V15Color, V15Tokens


# ---------------------------------------------------------------------------
# Path Cache (24×24 optical viewBox)
# ---------------------------------------------------------------------------

_PARSED_PATH_CACHE: dict[str, Optional[Gsk.Path]] = {}
_SVG_ADJACENT_DOT_RE = re.compile(r"(\d+\.\d+|\.\d+)(?=\.)")
_SVG_ADJACENT_SIGN_RE = re.compile(r"(\d)(?=-)")
_SVG_LEADING_DOT_RE = re.compile(r"(^|[\s,a-zA-Z-])\.(\d)")


def _normalize_svg_path(d: str) -> str:
    """Separates compact SVG decimal/sign tokens (e.g. `1.75.75`, `-.95.8`) for strict `Gsk.Path.parse`."""
    s = d
    while True:
        nxt = _SVG_ADJACENT_DOT_RE.sub(r"\1 ", s)
        if nxt == s:
            break
        s = nxt
    s = _SVG_ADJACENT_SIGN_RE.sub(r"\1 ", s)
    s = _SVG_LEADING_DOT_RE.sub(r"\g<1>0.\2", s)
    return s


def parse_svg_path(d: str) -> Optional[Gsk.Path]:
    cached = _PARSED_PATH_CACHE.get(d)
    if d in _PARSED_PATH_CACHE:
        return cached
    normalized = _normalize_svg_path(d)
    try:
        path = Gsk.Path.parse(normalized)
    except Exception:
        path = None
    _PARSED_PATH_CACHE[d] = path
    return path


def _make_stroke(width: float) -> Gsk.Stroke:
    st = Gsk.Stroke.new(float(width))
    st.set_line_cap(Gsk.LineCap.ROUND)
    st.set_line_join(Gsk.LineJoin.ROUND)
    return st


def _append_stroke_d(snapshot: Gtk.Snapshot, d: str, color: ColorRGBA, stroke_width: float) -> None:
    path = parse_svg_path(d)
    if path is not None:
        snapshot.append_stroke(path, _make_stroke(stroke_width), color.to_gdk())


def _append_fill_d(snapshot: Gtk.Snapshot, d: str, color: ColorRGBA) -> None:
    path = parse_svg_path(d)
    if path is not None:
        snapshot.append_fill(path, Gsk.FillRule.WINDING, color.to_gdk())


def _append_rounded_rect_stroke(
    snapshot: Gtk.Snapshot,
    x: float,
    y: float,
    w: float,
    h: float,
    r: float,
    color: ColorRGBA,
    stroke_width: float,
) -> None:
    rr = Gsk.RoundedRect()
    rr.init_from_rect(Graphene.Rect().init(x, y, w, h), r)
    pb = Gsk.PathBuilder.new()
    pb.add_rounded_rect(rr)
    snapshot.append_stroke(pb.to_path(), _make_stroke(stroke_width), color.to_gdk())


def _append_rounded_rect_fill(
    snapshot: Gtk.Snapshot,
    x: float,
    y: float,
    w: float,
    h: float,
    r: float,
    color: ColorRGBA,
) -> None:
    rr = Gsk.RoundedRect()
    rr.init_from_rect(Graphene.Rect().init(x, y, w, h), r)
    pb = Gsk.PathBuilder.new()
    pb.add_rounded_rect(rr)
    snapshot.append_fill(pb.to_path(), Gsk.FillRule.WINDING, color.to_gdk())


def _append_circle(
    snapshot: Gtk.Snapshot,
    cx: float,
    cy: float,
    radius: float,
    color: ColorRGBA,
    fill: bool = False,
    stroke_width: float = 1.6,
) -> None:
    pb = Gsk.PathBuilder.new()
    pb.add_circle(Graphene.Point().init(cx, cy), radius)
    path = pb.to_path()
    if fill:
        snapshot.append_fill(path, Gsk.FillRule.WINDING, color.to_gdk())
    else:
        snapshot.append_stroke(path, _make_stroke(stroke_width), color.to_gdk())


def _append_ellipse(
    snapshot: Gtk.Snapshot,
    cx: float,
    cy: float,
    rx: float,
    ry: float,
    color: ColorRGBA,
    fill: bool = False,
    stroke_width: float = 1.6,
) -> None:
    d = f"M {cx - rx} {cy} A {rx} {ry} 0 1 0 {cx + rx} {cy} A {rx} {ry} 0 1 0 {cx - rx} {cy} Z"
    if fill:
        _append_fill_d(snapshot, d, color)
    else:
        _append_stroke_d(snapshot, d, color, stroke_width)


def _append_monogram(
    snapshot: Gtk.Snapshot,
    pango_ctx: Optional[Pango.Context],
    text: str,
    color: ColorRGBA,
    font_size: float,
) -> None:
    if pango_ctx is None or not text:
        return
    layout = Pango.Layout.new(pango_ctx)
    desc = Pango.FontDescription.from_string(f"Sans Bold {font_size:.2f}px")
    layout.set_font_description(desc)
    layout.set_text(text, -1)
    _, logical = layout.get_pixel_extents()
    tx = (24.0 - float(logical.width)) * 0.5 - float(logical.x)
    ty = (24.0 - float(logical.height)) * 0.5 - float(logical.y)
    snapshot.save()
    snapshot.translate(Graphene.Point().init(tx, ty))
    snapshot.append_layout(layout, color.to_gdk())
    snapshot.restore()


# ---------------------------------------------------------------------------
# Action Glyphs (24×24 SVG grid)
# ---------------------------------------------------------------------------

ACTION_PATHS_STROKE: dict[str, str] = {
    # V15 `paths.remove`: M7.25 7.25 16.75 16.75 M16.75 7.25 7.25 16.75
    "close_x": "M7.25 7.25 16.75 16.75M16.75 7.25 7.25 16.75",
    "close": "M7 7 17 17M17 7 7 17",
    "check": "M5 12 9 16 19 6",
    "external": "M14 5h5v5M19 5l-9 9M17 13v5a1 1 0 0 1-1 1H6a1 1 0 0 1-1-1V8a1 1 0 0 1 1-1h5",
    "edit": "M 5 15.9 L 15.7 5.2 a 2.1 2.1 0 0 1 3 0 l 0.1 0.1 a 2.1 2.1 0 0 1 0 3 L 8.1 19 H 5 z M 13.9 7 l 3.1 3.1 M 5 19 h 14",
    "expand": "M9 4.25H6.25a2 2 0 0 0-2 2V9m10.75-4.75h2.75a2 2 0 0 1 2 2V9M4.25 15v2.75a2 2 0 0 0 2 2H9m10.75-4.75v2.75a2 2 0 0 1-2 2H15",
    "restore": "M9 4.5v3A1.5 1.5 0 0 1 7.5 9h-3M15 4.5v3A1.5 1.5 0 0 0 16.5 9h3M9 19.5v-3A1.5 1.5 0 0 0 7.5 15h-3m10.5 4.5v-3a1.5 1.5 0 0 1 1.5-1.5h3",
    "plus": "M12 5.5v13M5.5 12h13",
    "left": "M14.5 6.75 9.25 12l5.25 5.25",
    "right": "M9.5 6.75 14.75 12 9.5 17.25",
    "logo": "M4 13c1-5 5-8 9-8 5 0 8 3 8 6 0 5-5 8-10 8-3 0-5-1-5-3 0-3 4-5 7-5 2 0 4 1 4 3M5 17l-2 3m13-15 3-2",
    "spark": "M12 2l2.5 7.5L22 12l-7.5 2.5L12 22l-2.5-7.5L2 12l7.5-2.5L12 2Z",
    "shield": "M12 3l8 3v6c0 5-4 8-8 10-4-2-8-5-8-10V6zM8 12l3 3 5-6",
    "list": "M5 6h14M5 12h14M5 18h14",
}

_FOLDED_PAGE_D = "M6 3.5h8l4 4v13H6zM14 3.5v4h4"
_DB_CYLINDER_D = "M5 6v12c0 4 14 4 14 0V6M5 12c0 4 14 4 14 0"


class V15Glyphs:
    """Stateless GSK vector renderer for V15 operation and content identity glyphs."""

    @staticmethod
    def append_action(
        snapshot: Gtk.Snapshot,
        name: str,
        size: float,
        color: ColorRGBA,
        stroke_width: float = 1.65,
    ) -> None:
        scale = size / 24.0
        snapshot.save()
        snapshot.scale(scale, scale)

        if name == "close_x":
            _append_stroke_d(snapshot, ACTION_PATHS_STROKE["close_x"], color, V15Tokens.Close.GLYPH_GRID_STROKE_WIDTH)
        elif name == "trash":
            # Built directly via Gsk.PathBuilder (zero SVG arc-parser dependency)
            pb = Gsk.PathBuilder.new()
            # Top lid bar
            pb.move_to(4.75, 6.75)
            pb.line_to(19.25, 6.75)
            # Top handle arch
            pb.move_to(9.0, 6.75)
            pb.line_to(9.0, 5.2)
            pb.cubic_to(9.0, 4.25, 9.8, 3.5, 10.75, 3.5)
            pb.line_to(13.25, 3.5)
            pb.cubic_to(14.2, 3.5, 15.0, 4.25, 15.0, 5.2)
            pb.line_to(15.0, 6.75)
            # Tapered bin body with rounded bottom corners
            pb.move_to(6.35, 7.1)
            pb.line_to(7.1, 17.65)
            pb.cubic_to(7.22, 19.2, 8.4, 20.3, 9.95, 20.3)
            pb.line_to(14.05, 20.3)
            pb.cubic_to(15.6, 20.3, 16.78, 19.2, 16.9, 17.65)
            pb.line_to(17.65, 7.1)
            # Inner vertical ribs
            pb.move_to(10.0, 10.75)
            pb.line_to(10.0, 16.15)
            pb.move_to(14.0, 10.75)
            pb.line_to(14.0, 16.15)
            snapshot.append_stroke(pb.to_path(), _make_stroke(stroke_width), color.to_gdk())
        elif name in ACTION_PATHS_STROKE:
            _append_stroke_d(snapshot, ACTION_PATHS_STROKE[name], color, stroke_width)
        elif name == "pin":
            snapshot.save()
            snapshot.translate(Graphene.Point().init(1.2, 1.2))
            snapshot.scale(0.9, 0.9)
            _append_stroke_d(
                snapshot,
                "M 14.7 3.6 l 5.7 5.7 -3.6 0.8 -3.1 4.6 -2.1 0.65 -3 -3 -3 -3 0.65 -2.1 4.6 -3.1 0.85 -3.55 Z",
                color,
                stroke_width,
            )
            snapshot.restore()
            _append_stroke_d(snapshot, "M10.1 13.9l-6 6", color, stroke_width)
        elif name == "copy":
            _append_rounded_rect_stroke(snapshot, 8.25, 8.25, 11.5, 11.5, 2.65, color, stroke_width)
            _append_stroke_d(
                snapshot,
                "M15.75 5.6V5.2A1.95 1.95 0 0 0 13.8 3.25H5.6A2.35 2.35 0 0 0 3.25 5.6v8.2a1.95 1.95 0 0 0 1.95 1.95h.4",
                color,
                stroke_width,
            )
        elif name == "search":
            _append_circle(snapshot, 10.4, 10.4, 6.15, color, fill=False, stroke_width=stroke_width)
            _append_stroke_d(snapshot, "M15 15l4.8 4.8", color, stroke_width)
        elif name == "play":
            _append_fill_d(snapshot, "M9 7.5 17.5 12 9 16.5Z", color)
        elif name == "lock":
            _append_rounded_rect_stroke(snapshot, 5.0, 11.0, 14.0, 9.0, 2.0, color, stroke_width)
            _append_stroke_d(snapshot, "M8 11V8a4 4 0 0 1 8 0v3", color, stroke_width)
        elif name == "more":
            for cx in (6.0, 12.0, 18.0):
                _append_circle(snapshot, cx, 12.0, 1.35, color, fill=True)
        elif name == "grid":
            for gx, gy in ((3.5, 3.5), (13.5, 3.5), (3.5, 13.5), (13.5, 13.5)):
                _append_rounded_rect_stroke(snapshot, gx, gy, 7.0, 7.0, 1.5, color, stroke_width)
        elif name == "zoomout":
            _append_circle(snapshot, 10.5, 10.5, 6.5, color, fill=False, stroke_width=stroke_width)
            _append_stroke_d(snapshot, "M15.5 15.5 20 20M7.5 10.5h6", color, stroke_width)
        elif name == "zoomin":
            _append_circle(snapshot, 10.5, 10.5, 6.5, color, fill=False, stroke_width=stroke_width)
            _append_stroke_d(snapshot, "M15.5 15.5 20 20M7.5 10.5h6M10.5 7.5v6", color, stroke_width)

        snapshot.restore()

    @classmethod
    def append_identity(
        cls,
        snapshot: Gtk.Snapshot,
        identity: ContentIdentity,
        size: float,
        is_dark: bool,
        pango_ctx: Optional[Pango.Context] = None,
        override_color: Optional[ColorRGBA] = None,
    ) -> None:
        color = override_color if override_color is not None else identity.tint_color(is_dark)
        scale = size / 24.0
        snapshot.save()
        snapshot.scale(scale, scale)

        gid = identity.glyph_id
        if gid.startswith("lang-"):
            cls._draw_language(snapshot, gid[5:], color, pango_ctx)
        else:
            cls._draw_semantic_type(snapshot, gid, color)

        snapshot.restore()

    @staticmethod
    def _draw_semantic_type(snapshot: Gtk.Snapshot, gid: str, color: ColorRGBA) -> None:
        sw = 1.6
        if gid == "text":
            _append_stroke_d(snapshot, "M5 6h14M12 6v13M9 19h6M5 6v3m14-3v3", color, sw)
        elif gid == "image":
            _append_rounded_rect_stroke(snapshot, 3.5, 4.5, 17.0, 15.0, 3.0, color, sw)
            _append_circle(snapshot, 9.0, 9.0, 1.4, color, fill=False, stroke_width=sw)
            _append_stroke_d(snapshot, "M4 17l5-4 3 3 4-5 4 5", color, sw)
        elif gid == "color":
            _append_stroke_d(
                snapshot,
                "M12 3.7c3.4 4.8 6.6 7.6 6.6 11a6.6 6.6 0 0 1-13.2 0c0-3.4 3.2-6.2 6.6-11ZM8.3 15.5c0 1.5 1 2.5 2.5 2.7",
                color,
                sw,
            )
        elif gid == "link":
            _append_rounded_rect_stroke(snapshot, 3.5, 4.0, 17.0, 16.0, 4.0, color, sw)
            _append_stroke_d(snapshot, "M4 8.5h16m-10 7 5-5m-4 0h4v4", color, sw)
            _append_circle(snapshot, 6.5, 6.3, 0.7, color, fill=True)
        elif gid == "pdf":
            _append_stroke_d(snapshot, _FOLDED_PAGE_D, color, sw)
            _append_stroke_d(
                snapshot,
                "M8.4 16.5c4.7-1 7.6-1.2 7.6-2.5 0-1.4-3.7.4-4.9 2.6-1.5 2.8-3.4.9-1.3-.9 2-1.6 3.3-7.8 1.9-7.7-1.7.1-.7 5.3 3.2 7.2",
                color,
                1.25,
            )
        elif gid == "doc":
            _append_stroke_d(snapshot, _FOLDED_PAGE_D + "M8.5 11h7M8.5 14h7M8.5 17h5", color, sw)
        elif gid == "sheet":
            _append_rounded_rect_stroke(snapshot, 4.0, 4.0, 16.0, 16.0, 2.5, color, sw)
            _append_stroke_d(snapshot, "M4 9h16M4 14.5h16M10 9v11M15 9v11", color, sw)
        elif gid == "csv":
            _append_rounded_rect_stroke(snapshot, 4.0, 4.0, 16.0, 16.0, 2.5, color, sw)
            _append_stroke_d(snapshot, "M4 9h16M4 14.5h16M10 9v11M15 9v11M6 6.5h5", color, sw)
        elif gid == "slides":
            _append_rounded_rect_stroke(snapshot, 3.5, 4.0, 17.0, 13.0, 2.0, color, sw)
            _append_stroke_d(snapshot, "M12 17v4m-4 0h8M7 13l3-3 3 2 4-5", color, sw)
        elif gid == "audio":
            _append_stroke_d(snapshot, "M9 17V6l10-2v11M9 9l10-2", color, sw)
            _append_ellipse(snapshot, 6.4, 17.5, 2.6, 2.0, color, fill=False, stroke_width=sw)
            _append_ellipse(snapshot, 16.4, 15.5, 2.6, 2.0, color, fill=False, stroke_width=sw)
        elif gid == "musicgroup":
            _append_stroke_d(snapshot, "M7 16V6l9-2v10M7 9l9-2M20 8v9a4 4 0 0 1-4 4h-5", color, sw)
            _append_ellipse(snapshot, 4.8, 16.4, 2.2, 1.7, color, fill=False, stroke_width=sw)
            _append_ellipse(snapshot, 13.8, 14.4, 2.2, 1.7, color, fill=False, stroke_width=sw)
        elif gid == "video":
            _append_rounded_rect_stroke(snapshot, 3.5, 5.0, 17.0, 14.0, 3.0, color, sw)
            _append_fill_d(snapshot, "M10 9l5 3-5 3Z", color)
        elif gid == "batch":
            _append_rounded_rect_stroke(snapshot, 7.0, 3.5, 13.0, 15.0, 2.5, color, sw)
            _append_stroke_d(snapshot, "M4 7v12a2 2 0 0 0 2 2h10M10 8h7m-7 4h5", color, sw)
        elif gid == "archive":
            _append_rounded_rect_stroke(snapshot, 4.0, 4.0, 16.0, 16.0, 3.0, color, sw)
            _append_stroke_d(snapshot, "M11 4v3h2v3h-2v3h2v3M10 16h4v2h-4z", color, sw)
        elif gid == "folder":
            _append_stroke_d(
                snapshot,
                "M3.5 8V6.5a2 2 0 0 1 2-2h5l2 2H19a2 2 0 0 1 2 2V18a2 2 0 0 1-2 2H5.5a2 2 0 0 1-2-2ZM4 10h16",
                color,
                sw,
            )
        elif gid == "font":
            _append_stroke_d(snapshot, "M4 19l6-14 6 14M6.5 14h7M17 13h4m-2 0v6", color, sw)
        elif gid == "package":
            _append_stroke_d(snapshot, "M12 3l9 5v8l-9 5-9-5V8zM3 8l9 5 9-5M12 13v8M8 5.3l8 4.5", color, sw)
        elif gid == "database":
            _append_ellipse(snapshot, 12.0, 6.0, 7.0, 3.0, color, fill=False, stroke_width=sw)
            _append_stroke_d(snapshot, _DB_CYLINDER_D, color, sw)
        else:
            _append_stroke_d(
                snapshot,
                _FOLDED_PAGE_D + "M10 12a2 2 0 1 1 3 1.7c-.7.5-1 1-1 1.8",
                color,
                sw,
            )
            _append_circle(snapshot, 12.0, 17.9, 0.8, color, fill=True)

    @staticmethod
    def _draw_language(
        snapshot: Gtk.Snapshot,
        lang: str,
        color: ColorRGBA,
        pango_ctx: Optional[Pango.Context],
    ) -> None:
        sw = 1.6
        white = ColorRGBA(1.0, 1.0, 1.0, 1.0)
        if lang == "js":
            _append_rounded_rect_fill(snapshot, 3.0, 3.0, 18.0, 18.0, 4.0, color)
            _append_stroke_d(
                snapshot,
                "M11 8v7q0 3-3 3-2 0-2.5-1.7M17.8 9.2q-4-2.4-4 1.1c0 2.1 4.5 1.4 4.5 4.6q0 3.6-5 1.6",
                white,
                1.7,
            )
        elif lang == "ts":
            _append_rounded_rect_fill(snapshot, 3.0, 3.0, 18.0, 18.0, 4.0, color)
            _append_stroke_d(
                snapshot,
                "M6 9h7m-3.5 0v8m9-7.1q-3.6-2.1-3.6 1c0 1.9 4 1.2 4 4q0 3.1-4.6 1.4",
                white,
                1.6,
            )
        elif lang == "go":
            _append_stroke_d(snapshot, "M2.5 8h4m-5 4h5m-3 4h3M13 9a4 4 0 1 0 0 6v-3h-3", color, sw)
            _append_ellipse(snapshot, 18.3, 12.0, 3.1, 4.1, color, fill=False, stroke_width=sw)
        elif lang == "php":
            _append_ellipse(snapshot, 12.0, 12.0, 10.0, 7.0, color, fill=True)
            _append_monogram(snapshot, pango_ctx, "php", white, 8.5)
        elif lang == "py":
            _append_fill_d(
                snapshot,
                "M11 3H8a3 3 0 0 0-3 3v4h8v2H5a3 3 0 0 0-3 3v1a4 4 0 0 0 4 4h4v-5a3 3 0 0 1 3-3h4V7a4 4 0 0 0-4-4Z",
                color,
            )
            _append_fill_d(
                snapshot,
                "M19 9h-4v5h-3v3a4 4 0 0 0 4 4h2a3 3 0 0 0 3-3v-6a3 3 0 0 0-2-3Z",
                color.scaled_alpha(0.52),
            )
            _append_circle(snapshot, 9.2, 6.2, 0.75, white, fill=True)
            _append_circle(snapshot, 15.8, 18.2, 0.75, white, fill=True)
        elif lang == "rs":
            _append_circle(snapshot, 12.0, 12.0, 8.0, color, fill=False, stroke_width=sw)
            _append_stroke_d(
                snapshot,
                "M12 2v2m0 16v2M2 12h2m16 0h2M5 5l1.5 1.5m11 11L19 19M5 19l1.5-1.5m11-11L19 5M9 16V8h4a2 2 0 0 1 0 4H9m4 0 3 4",
                color,
                sw,
            )
        elif lang in ("sh", "zsh", "fish", "ps1", "bat"):
            _append_rounded_rect_stroke(snapshot, 3.0, 4.5, 18.0, 15.0, 3.0, color, sw)
            _append_stroke_d(snapshot, "M7 9l3 3-3 3m6 0h4", color, sw)
        elif lang == "sql":
            _append_ellipse(snapshot, 12.0, 6.0, 7.0, 3.0, color, fill=False, stroke_width=sw)
            _append_stroke_d(snapshot, _DB_CYLINDER_D, color, sw)
        elif lang == "json":
            _append_stroke_d(
                snapshot,
                "M9 4C6 4 6 6 6 9c0 2-1 3-3 3 2 0 3 1 3 3 0 3 0 5 3 5M15 4c3 0 3 2 3 5 0 2 1 3 3 3-2 0-3 1-3 3 0 3 0 5-3 5",
                color,
                sw,
            )
        elif lang == "css":
            _append_fill_d(snapshot, "M5 3.5h14l-1.4 16-5.6 2-5.6-2Z", color)
            _append_stroke_d(snapshot, "M8.5 8h7l-.5 4H9m6 0-.4 4-2.6.9-2.7-.9-.2-1.5", white, 1.6)
        elif lang == "yaml":
            _append_rounded_rect_stroke(snapshot, 4.0, 4.0, 16.0, 16.0, 3.0, color, sw)
            _append_stroke_d(snapshot, "M8 8l4 5 4-5m-4 5v4", color, 2.0)
        elif lang in ("html", "unknown"):
            _append_stroke_d(snapshot, "M8 7l-5 5 5 5m8-10 5 5-5 5m-3-12-2 14", color, sw)
        elif lang == "svg":
            _append_stroke_d(snapshot, "M5 17 12 5 19 17ZM5 17h14", color, sw)
            for cx, cy in ((5.0, 17.0), (12.0, 5.0), (19.0, 17.0)):
                _append_circle(snapshot, cx, cy, 2.0, white, fill=True)
                _append_circle(snapshot, cx, cy, 2.0, color, fill=False, stroke_width=sw)
        elif lang == "md":
            _append_rounded_rect_stroke(snapshot, 3.0, 5.0, 18.0, 14.0, 2.0, color, sw)
            _append_stroke_d(snapshot, "M6 15V9l3 3 3-3v6m4-6v6m-2-2 2 2 2-2", color, sw)
        elif lang in ("cpp", "c", "cs"):
            _append_fill_d(snapshot, "M12 2l9 5v10l-9 5-9-5V7Z", color)
            lbl = "C++" if lang == "cpp" else ("C#" if lang == "cs" else "C")
            _append_monogram(snapshot, pango_ctx, lbl, white, 11.5 if lang == "c" else 8.2)
        elif lang == "java":
            _append_stroke_d(
                snapshot,
                "M6 12h10v4a4 4 0 0 1-4 4h-2a4 4 0 0 1-4-4zM16 13h2a2 2 0 0 1 0 4h-2M4 21h16M11 10c-4-3 6-4 2-8m3 8c-2-2 3-3 2-5",
                color,
                sw,
            )
        else:
            desc = V15ContentIdentityRegistry.shared().language_descriptor(lang)
            mono = desc.monogram
            fsize = 9.0 if len(mono) > 3 else (10.0 if len(mono) > 2 else 13.0)
            _append_monogram(snapshot, pango_ctx, mono, color, fsize)


class V15GlyphWidget(Gtk.Widget):
    """Lightweight GSK vector glyph widget for action or semantic identity icons."""

    def __init__(
        self,
        size: float = 18.0,
        action_name: Optional[str] = None,
        identity: Optional[ContentIdentity] = None,
        color: Optional[ColorRGBA] = None,
        is_dark: bool = False,
        stroke_width: float = 1.65,
    ) -> None:
        super().__init__()
        self._size = float(size)
        self._action_name = action_name
        self._identity = identity
        self._color = color
        self._is_dark = is_dark
        self._stroke_width = float(stroke_width)
        px = max(1, int(round(self._size)))
        self.set_size_request(px, px)
        self.set_halign(Gtk.Align.CENTER)
        self.set_valign(Gtk.Align.CENTER)
        self.set_can_target(False)

    def set_identity(
        self,
        identity: ContentIdentity,
        is_dark: bool,
        override_color: Optional[ColorRGBA] = None,
    ) -> None:
        self._identity = identity
        self._action_name = None
        self._is_dark = is_dark
        self._color = override_color
        self.queue_draw()

    def set_action(self, action_name: str, color: ColorRGBA, stroke_width: float = 1.65) -> None:
        self._action_name = action_name
        self._identity = None
        self._color = color
        self._stroke_width = stroke_width
        self.queue_draw()

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 1.0 or h < 1.0:
            return
        draw_size = min(w, h, self._size) if self._size > 0 else min(w, h)
        ox = (w - draw_size) * 0.5
        oy = (h - draw_size) * 0.5
        snapshot.save()
        snapshot.translate(Graphene.Point().init(ox, oy))
        if self._identity is not None:
            V15Glyphs.append_identity(
                snapshot,
                self._identity,
                size=draw_size,
                is_dark=self._is_dark,
                pango_ctx=self.get_pango_context(),
                override_color=self._color,
            )
        elif self._action_name is not None:
            V15Glyphs.append_action(
                snapshot,
                self._action_name,
                size=draw_size,
                color=self._color or V15Color.hex("#61728a"),
                stroke_width=self._stroke_width,
            )
        snapshot.restore()
