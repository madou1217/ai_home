"""Exact Paste Lumen V15 visual tokens, color math, cubic-bezier curves, and motion policy.

Sources of truth:
- `docs/architecture/lumen-v15-exact-tokens.md`
- `docs/design/v15/paste-lumen-v15.html` (all 9 `<style>` blocks + `body[data-platform=gnome]`)
- `docs/design/v15/README-Lumen-V15.md` (§19 > §18 > §17 > §16)

All dimensions are expressed in GTK4 logical pixels (1 DIP == 1 CSS px at 100% scale).
"""

from __future__ import annotations

import math
from dataclasses import dataclass
from typing import Optional

from gi.repository import Gsk

from ..api import ClipboardStore
from ..capabilities import Gdk, Gtk


@dataclass(frozen=True)
class ColorRGBA:
    """Immutable sRGB color in [0.0, 1.0]."""

    r: float
    g: float
    b: float
    a: float = 1.0

    def to_gdk(self) -> Gdk.RGBA:
        c = Gdk.RGBA()
        c.red = max(0.0, min(1.0, self.r))
        c.green = max(0.0, min(1.0, self.g))
        c.blue = max(0.0, min(1.0, self.b))
        c.alpha = max(0.0, min(1.0, self.a))
        return c

    def with_alpha(self, alpha: float) -> "ColorRGBA":
        return ColorRGBA(self.r, self.g, self.b, max(0.0, min(1.0, alpha)))

    def scaled_alpha(self, factor: float) -> "ColorRGBA":
        return ColorRGBA(self.r, self.g, self.b, max(0.0, min(1.0, self.a * factor)))

    def to_css(self) -> str:
        ri = max(0, min(255, int(round(self.r * 255))))
        gi = max(0, min(255, int(round(self.g * 255))))
        bi = max(0, min(255, int(round(self.b * 255))))
        if self.a >= 0.999:
            return f"#{ri:02x}{gi:02x}{bi:02x}"
        return f"rgba({ri}, {gi}, {bi}, {self.a:.4f})"


class V15Color:
    """Exact hex/CSS color parser and sRGB color math."""

    @staticmethod
    def hex(raw: str) -> ColorRGBA:
        trimmed = (raw or "").strip()
        stripped = trimmed[1:] if trimmed.startswith("#") else trimmed
        if len(stripped) == 3:
            expanded = "".join(ch * 2 for ch in stripped) + "ff"
        elif len(stripped) == 4:
            expanded = "".join(ch * 2 for ch in stripped)
        elif len(stripped) == 6:
            expanded = stripped + "ff"
        elif len(stripped) == 8:
            expanded = stripped
        else:
            return ColorRGBA(0.0, 0.0, 0.0, 1.0)

        try:
            val = int(expanded, 16)
        except ValueError:
            return ColorRGBA(0.0, 0.0, 0.0, 1.0)
        return ColorRGBA(
            r=((val >> 24) & 0xFF) / 255.0,
            g=((val >> 16) & 0xFF) / 255.0,
            b=((val >> 8) & 0xFF) / 255.0,
            a=(val & 0xFF) / 255.0,
        )

    @classmethod
    def parse_any(cls, raw: str) -> Optional[ColorRGBA]:
        trimmed = (raw or "").strip()
        if not trimmed:
            return None
        if trimmed.startswith("#"):
            body = trimmed[1:]
            if len(body) in (3, 4, 6, 8) and all(ch in "0123456789abcdefABCDEF" for ch in body):
                return cls.hex(trimmed)
            return None
        lower = trimmed.lower()
        if (lower.startswith("rgb(") or lower.startswith("rgba(")) and lower.endswith(")"):
            return cls._parse_rgb_fn(lower)
        if (lower.startswith("hsl(") or lower.startswith("hsla(")) and lower.endswith(")"):
            return cls._parse_hsl_fn(lower)
        return None

    @staticmethod
    def _parse_rgb_fn(raw: str) -> Optional[ColorRGBA]:
        inner = raw[raw.index("(") + 1 : -1]
        parts = [p.strip() for p in inner.replace("/", ",").split(",") if p.strip()]
        if len(parts) not in (3, 4):
            return None
        try:
            r = float(parts[0])
            g = float(parts[1])
            b = float(parts[2])
            a = float(parts[3]) if len(parts) == 4 else 1.0
        except ValueError:
            return None
        if not (0.0 <= r <= 255.0 and 0.0 <= g <= 255.0 and 0.0 <= b <= 255.0 and 0.0 <= a <= 1.0):
            return None
        return ColorRGBA(r / 255.0, g / 255.0, b / 255.0, a)

    @staticmethod
    def _parse_hsl_fn(raw: str) -> Optional[ColorRGBA]:
        inner = raw[raw.index("(") + 1 : -1]
        parts = [p.strip() for p in inner.replace("/", ",").split(",") if p.strip()]
        if len(parts) not in (3, 4):
            return None
        if not (parts[1].endswith("%") and parts[2].endswith("%")):
            return None
        try:
            h = float(parts[0].replace("deg", ""))
            s_pct = float(parts[1][:-1])
            l_pct = float(parts[2][:-1])
            a = float(parts[3]) if len(parts) == 4 else 1.0
        except ValueError:
            return None
        if not (0.0 <= s_pct <= 100.0 and 0.0 <= l_pct <= 100.0 and 0.0 <= a <= 1.0):
            return None
        hue = ((h % 360.0) + 360.0) % 360.0 / 360.0
        s = s_pct / 100.0
        l_val = l_pct / 100.0
        q = l_val * (1.0 + s) if l_val < 0.5 else l_val + s - l_val * s
        p = 2.0 * l_val - q

        def _hue_to_rgb(t_raw: float) -> float:
            t = t_raw
            if t < 0.0:
                t += 1.0
            if t > 1.0:
                t -= 1.0
            if t < 1.0 / 6.0:
                return p + (q - p) * 6.0 * t
            if t < 0.5:
                return q
            if t < 2.0 / 3.0:
                return p + (q - p) * (2.0 / 3.0 - t) * 6.0
            return p

        if s == 0.0:
            r = g = b = l_val
        else:
            r = _hue_to_rgb(hue + 1.0 / 3.0)
            g = _hue_to_rgb(hue)
            b = _hue_to_rgb(hue - 1.0 / 3.0)
        return ColorRGBA(r, g, b, a)

    @staticmethod
    def mix(base: ColorRGBA, target: ColorRGBA, ratio: float) -> ColorRGBA:
        t = max(0.0, min(1.0, ratio))
        inv = 1.0 - t
        return ColorRGBA(
            base.r * inv + target.r * t,
            base.g * inv + target.g * t,
            base.b * inv + target.b * t,
            base.a * inv + target.a * t,
        )

    @staticmethod
    def relative_luminance(color: ColorRGBA) -> float:
        def _lin(c: float) -> float:
            return c / 12.92 if c <= 0.03928 else math.pow((c + 0.055) / 1.055, 2.4)

        return 0.2126 * _lin(color.r) + 0.7152 * _lin(color.g) + 0.0722 * _lin(color.b)

    @staticmethod
    def to_hex_upper(color: ColorRGBA) -> str:
        ri = max(0, min(255, int(round(color.r * 255))))
        gi = max(0, min(255, int(round(color.g * 255))))
        bi = max(0, min(255, int(round(color.b * 255))))
        return f"#{ri:02X}{gi:02X}{bi:02X}"


@dataclass(frozen=True)
class V15CubicBezier:
    """CSS cubic-bezier(x1, y1, x2, y2) evaluator."""

    x1: float
    y1: float
    x2: float
    y2: float

    def evaluate(self, x: float) -> float:
        if x <= 0.0:
            return 0.0
        if x >= 1.0:
            return 1.0

        t = x
        for _ in range(8):
            cx = self._sample_x(t) - x
            dx = self._sample_dx(t)
            if abs(cx) < 1e-6 or abs(dx) < 1e-6:
                break
            t = max(0.0, min(1.0, t - cx / dx))

        if abs(self._sample_x(t) - x) > 1e-4:
            lo = 0.0
            hi = 1.0
            t = x
            for _ in range(14):
                mid = self._sample_x(t)
                if abs(mid - x) < 1e-6:
                    break
                if x > mid:
                    lo = t
                else:
                    hi = t
                t = 0.5 * (lo + hi)
        return self._sample_y(t)

    def _sample_x(self, t: float) -> float:
        u = 1.0 - t
        return 3.0 * u * u * t * self.x1 + 3.0 * u * t * t * self.x2 + t * t * t

    def _sample_y(self, t: float) -> float:
        u = 1.0 - t
        return 3.0 * u * u * t * self.y1 + 3.0 * u * t * t * self.y2 + t * t * t

    def _sample_dx(self, t: float) -> float:
        u = 1.0 - t
        return 3.0 * u * u * self.x1 + 6.0 * u * t * (self.x2 - self.x1) + 3.0 * t * t * (1.0 - self.x2)


@dataclass(frozen=True)
class V15ShadowSpec:
    offset_x: float
    offset_y: float  # CSS +Y downward (matches GTK/GSK coordinates)
    blur_radius: float
    color: ColorRGBA
    spread: float = 0.0


def make_gsk_stop(offset: float, color: ColorRGBA) -> Gsk.ColorStop:
    stop = Gsk.ColorStop()
    stop.offset = max(0.0, min(1.0, float(offset)))
    stop.color = color.to_gdk()
    return stop


class V15Motion:
    """Standalone V15 motion, transparency, and appearance capability resolver."""

    @staticmethod
    def system_animations_enabled() -> bool:
        settings = Gtk.Settings.get_default()
        if settings is not None:
            try:
                if not bool(settings.get_property("gtk-enable-animations")):
                    return False
            except Exception:
                pass
        return True

    @classmethod
    def is_enabled(cls) -> bool:
        store = ClipboardStore.shared()
        return bool(store.preferences.motion) and cls.system_animations_enabled()

    @classmethod
    def is_reduce_motion_active(cls) -> bool:
        return not cls.is_enabled()

    @staticmethod
    def is_reduce_transparency_active() -> bool:
        display = Gdk.Display.get_default()
        if display is not None:
            try:
                if not bool(display.is_composited()):
                    return True
            except Exception:
                pass
        return False

    @classmethod
    def particles_enabled(cls) -> bool:
        store = ClipboardStore.shared()
        return bool(store.preferences.particles) and cls.is_enabled()

    @staticmethod
    def glow_enabled() -> bool:
        return bool(ClipboardStore.shared().preferences.glow)

    @staticmethod
    def is_dark_theme() -> bool:
        return ClipboardStore.shared().preferences.theme == "dark"

    @staticmethod
    def source_visible() -> bool:
        return bool(getattr(ClipboardStore.shared().preferences, "source_visible", True))


class V15Tokens:
    """Verbatim Paste Lumen V15 visual tokens + Linux GNOME platform baseline."""

    class PlatformGNOME:
        """Linux content area overrides from `paste-lumen-v15.html` `body[data-platform=gnome]`."""

        FONT_FAMILY = "'Adwaita Sans', 'Cantarell', 'Noto Sans', 'Noto Sans CJK SC', sans-serif"
        MONO_FONT_FAMILY = "ui-monospace, 'Adwaita Mono', 'JetBrains Mono', 'DejaVu Sans Mono', 'Liberation Mono', monospace"
        APP_CORNER_RADIUS = 13.0
        TITLE_ROW_HEIGHT = 48.0
        ACCENT_LIGHT = V15Color.hex("#4e79c4")
        ACCENT_DARK = V15Color.hex("#a0b0ff")

        BG_LIGHT = V15Color.hex("#f9fafc")
        PANEL_LIGHT = V15Color.hex("#f1f3f7")
        INK_LIGHT = V15Color.hex("#202634")
        MUTED_LIGHT = V15Color.hex("#7a8190")
        LINE_LIGHT = V15Color.hex("#e2e6ee")

        BG_DARK = V15Color.hex("#171b25")
        PANEL_DARK = V15Color.hex("#202531")
        INK_DARK = V15Color.hex("#e9edf7")
        MUTED_DARK = V15Color.hex("#8d98aa")
        LINE_DARK = V15Color.hex("#303746")

    class Shell:
        """Orbit shelf backdrop (`.orbit` / `.shared-orbit`)."""

        MIN_HEIGHT = 218.0
        MAX_HEIGHT = 302.0
        VIEWPORT_HEIGHT_RATIO = 0.31

        # Light `.orbit`: linear-gradient(180deg, #e6f4ff39, #b3d0ed55 42%, #9bb3db68)
        LIGHT_GRADIENT_TOP = V15Color.hex("#e6f4ff39")
        LIGHT_GRADIENT_MID = V15Color.hex("#b3d0ed55")
        LIGHT_GRADIENT_MID_LOC = 0.42
        LIGHT_GRADIENT_BOTTOM = V15Color.hex("#9bb3db68")

        # Dark `.dark .orbit`: linear-gradient(180deg, #152a4770, #101d36a8)
        DARK_GRADIENT_TOP = V15Color.hex("#152a4770")
        DARK_GRADIENT_BOTTOM = V15Color.hex("#101d36a8")

        # Composited translucent shelf base backing calibrated to match the composited
        # cool slate-blue frosted glass luminance of `paste-lumen-v15.html`'s `.orbit`
        # (ensuring both light frosted cards and low-brightness `#e7f3ff`/`#f5faff`
        # Optical Dots preserve authentic optical contrast on Linux & uncomposited Xvfb).
        LIGHT_FROST_BACKING_TOP = V15Color.hex("#4b688ea8")
        LIGHT_FROST_BACKING_BOTTOM = V15Color.hex("#3b5578bd")
        DARK_FROST_BACKING_TOP = V15Color.hex("#112138cc")
        DARK_FROST_BACKING_BOTTOM = V15Color.hex("#0c162be3")

        LIGHT_REDUCE_TRANSPARENCY_TOP = V15Color.hex("#59789ff2")
        LIGHT_REDUCE_TRANSPARENCY_MID = V15Color.hex("#4d6b92f5")
        LIGHT_REDUCE_TRANSPARENCY_BOTTOM = V15Color.hex("#425d82f7")
        LIGHT_REDUCE_TRANSPARENCY_FILL = V15Color.hex("#4d6b92f5")
        DARK_REDUCE_TRANSPARENCY_TOP = V15Color.hex("#142239f5")
        DARK_REDUCE_TRANSPARENCY_BOTTOM = V15Color.hex("#0d172af8")
        DARK_REDUCE_TRANSPARENCY_FILL = V15Color.hex("#132036f5")

        LIGHT_TOP_INSET_LINE = V15Color.hex("#f6fcff95")
        DARK_TOP_INSET_LINE = V15Color.hex("#c2deff75")

        # `.orbit:after` 2px top specular hairline + pointer spotlight
        TOP_SPECULAR_HEIGHT = 2.0
        TOP_SPECULAR_GLOW_SPREAD = 2.0
        TOP_SPECULAR_STOPS = (
            (0.00, V15Color.hex("#e9faff12")),
            (0.20, V15Color.hex("#d8efff70")),
            (0.70, V15Color.hex("#e6edff90")),
            (1.00, V15Color.hex("#ffffff00")),
        )
        TOP_SPECULAR_POINTER_PEAK = V15Color.hex("#ffffff")
        TOP_SPECULAR_POINTER_MID = V15Color.hex("#d4f2ff")
        TOP_SPECULAR_POINTER_OUTER = V15Color.hex("#afd6ff70")
        TOP_SPECULAR_GLOW_COLOR = V15Color.hex("#c7e8ff60")
        TOP_SPECULAR_GLOW_SHADOW = V15ShadowSpec(0.0, 0.0, 14.0, V15Color.hex("#c7e8ff60"), spread=2.0)

        # `.orbit:before` ambient glows & oblique sheen
        LIGHT_POINTER_GLOW = V15Color.hex("#e8f5ff9e")
        LIGHT_SECONDARY_GLOW = V15Color.hex("#c5b8ff44")
        LIGHT_OBLIQUE_SHEEN_DEGREES = 100.0
        LIGHT_OBLIQUE_SHEEN_PEAK = V15Color.hex("#d8f5ff22")
        LIGHT_OBLIQUE_SHEEN_LOC = 0.43
        DARK_POINTER_GLOW = V15Color.hex("#8ab8ff55")
        DARK_SECONDARY_GLOW = V15Color.hex("#9378e42b")

        # Enter/exit & card arrival choreography
        ENTER_DURATION = 0.52
        ENTER_CURVE = V15CubicBezier(0.19, 1.0, 0.25, 1.0)
        EXIT_DURATION = 0.32
        EXIT_CURVE = V15CubicBezier(0.40, 0.0, 0.50, 1.0)

        CARD_ARRIVAL_DURATION = 0.48
        CARD_ARRIVAL_CURVE = V15CubicBezier(0.18, 0.86, 0.26, 1.0)
        CARD_ARRIVAL_STAGGER = 0.015
        CARD_ARRIVAL_MAX_STAGGER_INDEX = 12
        CARD_ARRIVAL_OFFSET_Y = 20.0

        EMPTY_TEXT_COLOR = V15Color.hex("#f1f5ff")
        EMPTY_TEXT_SHADOW = V15Color.hex("#23344f")

        @classmethod
        def height(cls, screen_height: float) -> float:
            return min(cls.MAX_HEIGHT, max(cls.MIN_HEIGHT, round(screen_height * cls.VIEWPORT_HEIGHT_RATIO)))

    class Rail:
        """Rail container (`.shared-orbit .rail`)."""

        LEFT_SHIFT_FOR_DOTS = 38.0
        PADDING_LEFT = 12.0
        PADDING_RIGHT = 25.0
        PADDING_TOP = 22.0
        PADDING_BOTTOM = 15.0
        GAP = 13.0

        DRAG_PAN_THRESHOLD = 7.0
        PRESERVE_VIEWPORT_SCROLL_THRESHOLD = 8.0

        CATEGORY_EXIT_DURATION = 0.21
        CATEGORY_EXIT_CURVE = V15CubicBezier(0.35, 0.0, 0.30, 1.0)
        CATEGORY_EXIT_OFFSET_Y = 24.0
        CATEGORY_ENTER_DURATION = 0.37
        CATEGORY_ENTER_CURVE = V15CubicBezier(0.18, 0.85, 0.25, 1.0)
        CATEGORY_ENTER_OFFSET_Y = 22.0

    class Card:
        """Orbit card (`.clip` + `.rail .clip.v10card` + V15 final)."""

        MIN_WIDTH = 166.0
        MAX_WIDTH = 220.0
        WIDTH_RAIL_RATIO = 0.143

        MIN_HEIGHT = 148.0
        MAX_HEIGHT = 242.0
        CORNER_RADIUS = 16.0

        BORDER_WIDTH = 1.0
        LIGHT_BORDER_COLOR = V15Color.hex("#ffffff95")
        DARK_BORDER_COLOR = V15Color.hex("#9fb8df4a")
        LIGHT_SELECTED_BORDER_COLOR = V15Color.hex("#f8fcff")
        DARK_SELECTED_BORDER_COLOR = V15Color.hex("#d4eaff")

        LIGHT_GRADIENT_DEGREES = 155.0
        LIGHT_GRADIENT_START = V15Color.hex("#fbfdfff5")
        LIGHT_GRADIENT_END = V15Color.hex("#e2eaf6ed")

        DARK_GRADIENT_DEGREES = 145.0
        DARK_GRADIENT_START = V15Color.hex("#344660ef")
        DARK_GRADIENT_END = V15Color.hex("#202e44f2")

        LIGHT_SHADOW = V15ShadowSpec(0.0, 6.0, 18.0, V15Color.hex("#142a4220"))
        DARK_SHADOW = V15ShadowSpec(0.0, 6.0, 18.0, V15Color.hex("#050a1844"))

        LIGHT_SELECTED_SHADOW = V15ShadowSpec(0.0, 12.0, 27.0, V15Color.hex("#173b5840"))
        LIGHT_SELECTED_GLOW = V15ShadowSpec(0.0, 0.0, 19.0, V15Color.hex("#c9edff8c"))
        DARK_SELECTED_SHADOW = V15ShadowSpec(0.0, 12.0, 25.0, V15Color.hex("#00000055"))
        DARK_SELECTED_GLOW = V15ShadowSpec(0.0, 0.0, 17.0, V15Color.hex("#94caff70"))

        LIGHT_SELECTED_INNER_RING = V15Color.hex("#ffffff")
        DARK_SELECTED_INNER_RING = V15Color.hex("#bcd9ff")
        LIGHT_SELECTED_INNER_HIGHLIGHT = V15Color.hex("#ffffff99")
        DARK_SELECTED_INNER_HIGHLIGHT = V15Color.hex("#c7e0ff4a")
        SELECTED_INNER_HIGHLIGHT_HEIGHT = 8.0
        SELECTED_LIGHT_PASS_DEGREES = 122.0
        SELECTED_LIGHT_PASS_DURATION = 0.85
        SELECTED_LIGHT_PASS_PEAK = V15Color.hex("#ffffff33")
        SELECTED_LIGHT_PASS_STEADY_OPACITY = 0.38

        LIGHT_SPECULAR_SHEEN = V15Color.hex("#ffffff99")
        DARK_SPECULAR_SHEEN = V15Color.hex("#b3d3ff55")
        SPECULAR_SHEEN_ACTIVE_OPACITY = 0.65

        LIGHT_INK = V15Color.hex("#20324b")
        DARK_INK = V15Color.hex("#eaf1ff")
        LIGHT_SECONDARY_INK = V15Color.hex("#4c5c75")
        DARK_SECONDARY_INK = V15Color.hex("#c1d0e5")

        # Unified lift (same variable drives card & sibling close button)
        LIFT_DEFAULT = 0.0
        LIFT_NEAR = -2.0
        LIFT_HOVER = -5.0
        LIFT_SELECTED = -7.0
        LIFT_DURATION = 0.32
        LIFT_CURVE = V15CubicBezier(0.20, 0.90, 0.25, 1.20)

        PASTE_LIFT_OFFSET_Y = -22.0
        PASTE_LIFT_SCALE = 0.96
        PASTE_LIFT_OPACITY = 0.30
        PASTE_FEEDBACK_DURATION = 0.25

        @classmethod
        def width(cls, rail_width: float) -> float:
            return min(cls.MAX_WIDTH, max(cls.MIN_WIDTH, round(rail_width * cls.WIDTH_RAIL_RATIO)))

        @classmethod
        def height(cls, panel_height: float) -> float:
            avail = panel_height - V15Tokens.Rail.PADDING_TOP - V15Tokens.Rail.PADDING_BOTTOM
            return min(cls.MAX_HEIGHT, max(cls.MIN_HEIGHT, avail))

    class Header:
        """Orbit card header (`.clip-head` / `.v10kind` / `.time`)."""

        HEIGHT = 34.0
        PADDING_LEFT = 12.0
        PADDING_RIGHT_DEFAULT = 12.0
        PADDING_RIGHT_HOVER = 43.0
        GAP = 7.0
        GLYPH_SIZE = 18.0

        KIND_FONT_SIZE = 10.0
        KIND_LIGHT_COLOR = V15Color.hex("#61728a")
        KIND_DARK_COLOR = V15Color.hex("#a9bbd4")

        TIME_FONT_SIZE = 10.5
        TIME_LIGHT_COLOR = V15Color.hex("#61728a")
        TIME_DARK_COLOR = V15Color.hex("#a9bbd4")

        YIELD_DURATION = 0.21
        YIELD_LEAVE_DELAY = 0.10
        YIELD_CURVE = V15CubicBezier(0.22, 0.80, 0.22, 1.00)

    class Close:
        """Orbit close affordance (`.clip-remove` + `::before` + `.ico`, §19.1)."""

        HIT_SIZE = 28.0
        TOP_OFFSET = 4.0
        RIGHT_OFFSET = 7.0

        SURFACE_INSET = 3.0
        SURFACE_SIZE = 22.0
        SURFACE_GRADIENT_DEGREES = 145.0

        GLYPH_SIZE = 13.0
        GLYPH_GRID_STROKE_WIDTH = 1.9

        LIGHT_SURFACE_START = V15Color.hex("#f9fbffff")
        LIGHT_SURFACE_END = V15Color.hex("#e4ebf6f0")
        LIGHT_INNER_BORDER_WIDTH = 0.6
        LIGHT_INNER_BORDER_COLOR = V15Color.hex("#ffffffef")
        LIGHT_SURFACE_SHADOW = V15ShadowSpec(0.0, 1.0, 4.0, V15Color.hex("#243b5c22"))

        LIGHT_GLYPH_COLOR = V15Color.hex("#53647b")
        LIGHT_HOVER_GLYPH_COLOR = V15Color.hex("#a63e55")
        LIGHT_HOVER_SURFACE_FILL = V15Color.hex("#fff1f3")
        LIGHT_HOVER_BORDER_COLOR = V15Color.hex("#ffffff")
        LIGHT_HOVER_SHADOW = V15ShadowSpec(0.0, 2.0, 7.0, V15Color.hex("#b9698130"))

        DARK_SURFACE_START = V15Color.hex("#53637b")
        DARK_SURFACE_END = V15Color.hex("#394960")
        DARK_INNER_BORDER_COLOR = V15Color.hex("#c1d4ef55")
        DARK_SURFACE_SHADOW = V15ShadowSpec(0.0, 1.0, 5.0, V15Color.hex("#080f252e"))
        DARK_GLYPH_COLOR = V15Color.hex("#d9e5f6")
        DARK_HOVER_GLYPH_COLOR = V15Color.hex("#ffe0e6")
        DARK_HOVER_SURFACE_FILL = V15Color.hex("#644454")

        HIDDEN_SCALE = 0.80
        REVEALED_SCALE = 1.00
        HOVER_SCALE = 1.08
        PRESS_SCALE = 0.88
        HOVER_GLYPH_ROTATION_DEG = 90.0
        HOVER_GLYPH_SCALE = 0.95

        OPACITY_DURATION = 0.10
        REVEAL_OPACITY_DELAY = 0.145
        SCALE_DURATION = 0.24
        REVEAL_SCALE_DELAY = 0.085
        SCALE_CURVE = V15CubicBezier(0.20, 0.80, 0.20, 1.00)
        GLYPH_HOVER_DURATION = 0.28
        GLYPH_HOVER_CURVE = V15CubicBezier(0.20, 0.80, 0.20, 1.00)
        SURFACE_COLOR_DURATION = 0.18
        GLYPH_COLOR_DURATION = 0.16

        FOCUS_RING_WIDTH = 2.0
        FOCUS_RING_OFFSET = 1.0
        FOCUS_RING_COLOR = V15Color.hex("#6c9eff")

    class Body:
        """Card body (`.clip-main` / `.v10text` / `.v10title` / `.v10code`)."""

        PADDING_TOP = 6.0
        PADDING_HORIZONTAL = 12.0
        PADDING_BOTTOM = 3.0
        GAP = 5.0

        TITLE_FONT_SIZE = 12.5
        TITLE_FONT_WEIGHT = 590
        TITLE_LINE_HEIGHT = 1.35
        TITLE_KERN = -0.15

        TEXT_FONT_SIZE = 13.0
        TEXT_LINE_HEIGHT = 1.56
        TEXT_KERN = -0.07
        TEXT_MAX_LINES = 6

        # Prototype `.v10card .v10code`: bg #1f2b3e, fg #cfdeef, 10.5px mono,
        # line-height 1.5-1.6 (1.55), radius 8, padding 10, white-space pre, overflow hidden, flex 1.
        CODE_FONT_SIZE = 10.5
        CODE_LINE_HEIGHT = 1.55
        CODE_BACKGROUND = V15Color.hex("#1f2b3e")
        CODE_CORNER_RADIUS = 8.0
        CODE_PADDING = 10.0
        CODE_TEXT_COLOR = V15Color.hex("#cfdeef")
        CODE_MAX_LINES = 9

        CODE_KEYWORD = V15Color.hex("#c5a4ff")
        CODE_KEYWORD_GO = V15Color.hex("#6bdad6")
        CODE_KEYWORD_PY = V15Color.hex("#f1ba8d")
        CODE_STRING = V15Color.hex("#a8d7a2")
        CODE_FUNCTION = V15Color.hex("#9acbff")
        CODE_COMMENT = V15Color.hex("#8797ac")
        CODE_NUMBER = V15Color.hex("#edb58a")
        CODE_VARIABLE_PHP = V15Color.hex("#ffbb9f")

        VISUAL_CORNER_RADIUS = 9.0
        VISUAL_TILE_GLYPH_SIZE = 42.0
        PAPER_WELL_LIGHT_BG = V15Color.hex("#c3d0e444")
        PAPER_WELL_DARK_BG = V15Color.hex("#ffffff14")
        SWATCH_FONT_SIZE = 14.0
        SWATCH_BADGE_FONT_SIZE = 9.0
        LINK_MARK_FONT_SIZE = 22.0
        LINK_DOMAIN_FONT_SIZE = 10.0
        LINK_DESC_FONT_SIZE = 11.5
        VIDEO_PLAY_BADGE_SIZE = 32.0
        VIDEO_PLAY_BADGE_BG = V15Color.hex("#1b2d4b88")

    class Footer:
        """Card footer (`.clip-foot` / `.key`)."""

        MIN_HEIGHT = 31.0
        PADDING_TOP = 8.0
        PADDING_HORIZONTAL = 12.0
        PADDING_BOTTOM = 10.0
        GAP = 6.0

        SOURCE_ICON_SIZE = 16.0
        SOURCE_ICON_CORNER_RADIUS = 5.0
        SOURCE_FALLBACK_BG = V15Color.hex("#8296b4")
        SOURCE_NAME_FONT_SIZE = 10.0
        SOURCE_LIGHT_COLOR = V15Color.hex("#78869d")
        SOURCE_DARK_COLOR = V15Color.hex("#a9bbd4")

        PIN_GLYPH_SIZE = 12.0
        PIN_COLOR = V15Color.hex("#6589d7")

        KEY_MIN_WIDTH = 19.0
        KEY_HEIGHT = 19.0
        KEY_CORNER_RADIUS = 5.0
        KEY_FONT_SIZE = 10.0
        KEY_LIGHT_BG = V15Color.hex("#5a739c13")
        KEY_LIGHT_TEXT = V15Color.hex("#657693")
        KEY_DARK_BG = V15Color.hex("#aac4ff15")
        KEY_DARK_TEXT = V15Color.hex("#b1c5e5")
        KEY_SELECTED_BG = V15Color.hex("#7596da")
        KEY_SELECTED_TEXT = V15Color.hex("#ffffff")
        KEY_SELECTED_GLOW = V15ShadowSpec(0.0, 0.0, 10.0, V15Color.hex("#80aaff80"))

    class Dots:
        """Optical Dots 3.0 navigator (`.type-dock` / `.type-dot` / `.type-bubble`)."""

        COLUMN_WIDTH = 38.0
        STEP_HEIGHT = 26.0
        VISIBLE_COUNT = 5
        WINDOW_HEIGHT = STEP_HEIGHT * VISIBLE_COUNT  # 130 DIP

        DOT_DIAMETER = 5.0
        LIGHT_DOT_COLOR = V15Color.hex("#e7f3ff")
        LIGHT_ACTIVE_DOT_COLOR = V15Color.hex("#f5faff")
        DARK_DOT_COLOR = V15Color.hex("#d6eaff")
        DARK_ACTIVE_DOT_COLOR = V15Color.hex("#ffffff")

        IDLE_SCALE = 0.78
        IDLE_EDGE_SCALE = 0.70
        IDLE_OPACITY = 0.24
        IDLE_EMPTY_OPACITY = 0.13
        IDLE_ACTIVE_SCALE = 1.12
        IDLE_ACTIVE_OPACITY = 0.43
        IDLE_ACTIVE_GLOW = V15ShadowSpec(0.0, 0.0, 5.0, V15Color.hex("#e1f4ff50"))

        AWAKE_SCALE = 1.00
        AWAKE_OPACITY = 0.65
        AWAKE_EMPTY_OPACITY = 0.26
        AWAKE_ACTIVE_SCALE = 1.80
        AWAKE_ACTIVE_OPACITY = 1.00
        AWAKE_ACTIVE_GLOW = V15ShadowSpec(0.0, 0.0, 9.0, V15Color.hex("#c8eaff"))
        HOVER_SCALE = 1.65
        HOVER_ACTIVE_SCALE = 1.85
        PRESS_SCALE = 0.85

        TRACK_SLIDE_DURATION = 0.46
        TRACK_SLIDE_CURVE = V15CubicBezier(0.18, 0.86, 0.22, 1.00)
        SCALE_DURATION = 0.32
        SCALE_CURVE = V15CubicBezier(0.20, 0.75, 0.20, 1.00)
        OPACITY_DURATION = 0.26
        SLEEP_DELAY = 0.90
        HOVER_STAGGER_DURATION = 0.28
        HOVER_STAGGER_PER_STEP = 0.040
        HOVER_STAGGER_REVERSE_PENALTY = 0.020
        SWITCH_PULSE_DURATION = 0.36
        SWITCH_PULSE_PER_STEP = 0.045
        WHEEL_ACCUMULATOR_THRESHOLD = 42.0
        WHEEL_RESET_INTERVAL = 0.18

        BUBBLE_LEFT_OFFSET = 37.0
        BUBBLE_LIGHT_BG = V15Color.hex("#f5f9ffed")
        BUBBLE_LIGHT_TEXT = V15Color.hex("#415a7d")
        BUBBLE_DARK_BG = V15Color.hex("#263b58ef")
        BUBBLE_DARK_TEXT = V15Color.hex("#e8f3ff")
        BUBBLE_DARK_BORDER = V15Color.hex("#b2cced66")
        BUBBLE_CORNER_RADIUS = 7.0
        BUBBLE_PAD_V = 6.0
        BUBBLE_PAD_H = 9.0
        BUBBLE_FONT_SIZE = 11.0
        BUBBLE_SHADOW = V15ShadowSpec(0.0, 6.0, 18.0, V15Color.hex("#1d36552c"))
        BUBBLE_OPACITY_DURATION = 0.25
        BUBBLE_TRANSFORM_DURATION = 0.40
        BUBBLE_TRANSFORM_CURVE = V15CubicBezier(0.18, 0.86, 0.22, 1.00)

    class Particles:
        """Soft Dissolution & Capture Particles (§18.4, HTML lines 614-665)."""

        DISSOLVE_FRONT_DURATION = 0.48
        DISSOLVE_FRONT_START_DELAY = 0.015
        DISSOLVE_PARTICLE_LIFE_MIN = 0.32
        DISSOLVE_PARTICLE_LIFE_RANGE = 0.18  # 320..500ms
        DISSOLVE_PARTICLE_START_BASE = 0.020
        DISSOLVE_PARTICLE_PHASE_SPAN = 0.365
        DISSOLVE_PEAK_ALPHA = 0.58
        DISSOLVE_HOLD_DURATION = 0.92
        DISSOLVE_NO_PARTICLES_HOLD_DURATION = 0.18
        DISSOLVE_REFLOW_DURATION = 0.42
        DISSOLVE_REFLOW_CURVE = V15CubicBezier(0.28, 0.58, 0.26, 1.00)
        DISSOLVE_MASK_ANGLE_DEGREES = 68.0

        CAPTURE_DURATION = 0.90
        CAPTURE_PEAK_ALPHA = 0.58
        CAPTURE_MASK_ANGLE_DEGREES = 138.0
        CAPTURE_REFLOW_DURATION = 0.46
        CAPTURE_REFLOW_CURVE = V15CubicBezier(0.16, 1.00, 0.25, 1.00)
        RESTORE_SLOT_EXPAND_DURATION = 0.38

        FALLBACK_PALETTE_CODE = (
            V15Color.hex("#a5c8f5"),
            V15Color.hex("#b6a1eb"),
            V15Color.hex("#91d6cb"),
            V15Color.hex("#f4f9ff"),
        )
        FALLBACK_PALETTE_IMAGE = (
            V15Color.hex("#88addb"),
            V15Color.hex("#c5c8f2"),
            V15Color.hex("#f4e1f6"),
            V15Color.hex("#e7f8ff"),
        )
        FALLBACK_PALETTE_LINK = (
            V15Color.hex("#b0dce5"),
            V15Color.hex("#9bb9e9"),
            V15Color.hex("#f0f8ff"),
        )
        FALLBACK_PALETTE_DEFAULT = (
            V15Color.hex("#a9c8eb"),
            V15Color.hex("#c6d7f5"),
            V15Color.hex("#edf7ff"),
            V15Color.hex("#f8fdff"),
        )

    class Toast:
        """Floating toast banner (`.toast`)."""

        BACKGROUND = V15Color.hex("#20324de8")
        BORDER_COLOR = V15Color.hex("#ffffff38")
        TEXT_COLOR = V15Color.hex("#ffffff")
        ACTION_COLOR = V15Color.hex("#b9d9ff")
        CORNER_RADIUS = 13.0
        PADDING_VERTICAL = 11.0
        PADDING_HORIZONTAL = 17.0
        FONT_SIZE = 12.0
        GAP = 9.0
        AUTO_DISMISS_DELAY = 3.2
        SHADOW = V15ShadowSpec(0.0, 8.0, 28.0, V15Color.hex("#10213a4d"))


class V15CssProvider:
    """Scoped GTK4 CSS provider for V15 surfaces (strictly `.v15-*`, zero V7 reuse)."""

    _installed = False
    _provider: Optional[Gtk.CssProvider] = None

    CSS = f"""
window.v15-orbit-window,
window.v15-orbit-window.background {{
  background-color: transparent;
  background-image: none;
  box-shadow: none;
  border: none;
  font-family: {V15Tokens.PlatformGNOME.FONT_FAMILY};
}}

.v15-orbit-empty {{
  color: #f1f5ff;
  font-size: 13px;
  font-weight: 500;
  text-shadow: 0 1px 8px #23344f;
}}

.v15-card-kind {{
  font-size: 10px;
  font-weight: 500;
  color: #61728a;
}}
.v15-dark .v15-card-kind {{
  color: #a9bbd4;
}}

.v15-card-time {{
  font-size: 10.5px;
  font-weight: 400;
  font-feature-settings: "tnum" 1;
  color: #61728a;
}}
.v15-dark .v15-card-time {{
  color: #a9bbd4;
}}

.v15-card-title {{
  font-size: 12.5px;
  font-weight: 590;
  line-height: 1.35;
  letter-spacing: -0.15px;
  color: #20324b;
}}
.v15-dark .v15-card-title {{
  color: #eaf1ff;
}}

.v15-card-text {{
  font-size: 13px;
  font-weight: 400;
  line-height: 1.56;
  letter-spacing: -0.07px;
  color: #20324b;
}}
.v15-dark .v15-card-text {{
  color: #eaf1ff;
}}

.v15-card-secondary {{
  font-size: 11px;
  color: #4c5c75;
}}
.v15-dark .v15-card-secondary {{
  color: #c1d0e5;
}}

.v15-card-code {{
  font-family: {V15Tokens.PlatformGNOME.MONO_FONT_FAMILY};
  font-size: 10.5px;
  line-height: 1.55;
  font-feature-settings: "liga" 0, "calt" 0;
  color: #cfdeef;
}}

.v15-card-source {{
  font-size: 10px;
  color: #78869d;
}}
.v15-dark .v15-card-source {{
  color: #a9bbd4;
}}

.v15-card-link-mark {{
  font-size: 22px;
  font-weight: 700;
  color: #20324b;
}}
.v15-dark .v15-card-link-mark {{
  color: #eaf1ff;
}}

.v15-card-link-domain {{
  font-size: 10px;
  color: rgba(76, 92, 117, 0.78);
}}
.v15-dark .v15-card-link-domain {{
  color: rgba(193, 208, 229, 0.78);
}}

.v15-card-link-desc {{
  font-size: 11.5px;
  color: rgba(76, 92, 117, 0.75);
}}
.v15-dark .v15-card-link-desc {{
  color: rgba(193, 208, 229, 0.75);
}}

.v15-card-member {{
  font-size: 10.5px;
  color: #4c5c75;
}}
.v15-dark .v15-card-member {{
  color: #c1d0e5;
}}

.v15-card-key {{
  font-size: 10px;
  font-weight: 500;
  font-feature-settings: "tnum" 1;
}}

.v15-toast-btn {{
  background: transparent;
  border: none;
  box-shadow: none;
  padding: 0 2px;
  min-width: 0;
  min-height: 0;
  color: #b9d9ff;
  font-size: 12px;
  font-weight: 500;
  text-decoration-line: underline;
}}
.v15-toast-btn:hover {{
  color: #e4f0ff;
}}

popover.v15-orbit-menu > contents {{
  background-color: rgba(237, 244, 255, 0.94);
  color: #304464;
  border: 1px solid rgba(255, 255, 255, 0.70);
  border-radius: 12px;
  padding: 5px;
  box-shadow: 0 12px 40px rgba(21, 43, 80, 0.40);
}}
popover.v15-orbit-menu.v15-dark > contents {{
  background-color: rgba(37, 54, 77, 0.94);
  color: #d7e5fa;
  border-color: rgba(184, 213, 252, 0.38);
}}
popover.v15-orbit-menu modelbutton {{
  border-radius: 8px;
  padding: 7px 10px;
  font-size: 12px;
}}
popover.v15-orbit-menu modelbutton:hover {{
  background-color: rgba(176, 197, 231, 0.30);
}}
"""

    @classmethod
    def ensure_installed(cls) -> None:
        if cls._installed:
            return
        display = Gdk.Display.get_default()
        if display is None:
            return
        provider = Gtk.CssProvider()
        provider.load_from_string(cls.CSS)
        Gtk.StyleContext.add_provider_for_display(
            display,
            provider,
            Gtk.STYLE_PROVIDER_PRIORITY_APPLICATION + 10,
        )
        cls._provider = provider
        cls._installed = True
