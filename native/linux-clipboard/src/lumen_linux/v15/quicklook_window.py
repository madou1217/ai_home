"""Paste Lumen V15 — Strict Native Linux GTK4 Quick Look Peek Modal (`V15QuickLookWindow`).

Implements the prototype `peek` modal from `docs/design/v15/paste-lumen-v15.html`
and `docs/design/v15/README-Lumen-V15.md` (§3.3, §5.1, §7, §8, §13.1, §13.3, §14.3, §18.1):
- Window content width `640` DIP (clamped to 90% of monitor width, min `420`, resizable),
  opaque `var(--surface)` background (light `#f9fafc` / dark `#171b25`), `19px` rounded
  card surface with native GTK4 CSD system shadow (zero fake inner backdrop shade).
- Header row: `h2` `20px` / `-0.04em` tracking / `margin: 0 0 15px 0`; right-aligned
  `‹ n / m ›` multi-item pager (`32×32` hit targets, tabular counter, hidden on single item).
- Content well (`.detail-preview`): `var(--base)` (`#f5f7fb` / `#141e2d`), `12px` radius,
  `14px` padding, `min-height: 135`, compact `240` ceiling for text/code/generic file and
  adaptive expansion up to `420` for media/PDF/Office/ZIP/folder/image/color/CSV/collection.
- Bottom `43px` status & action row: inline semantic type · source · size metadata (or inline
  error feedback), `关闭` (`.secondary`), and `复制` / `粘贴` (`.primary`: `#5279df`, white
  text, `padding: 9px 14px`, radius `10px`, `12px/600`, `15px` GSK glyph).
- Keyboard contract: `Esc` closes & restores caller focus, `←`/`→` switches queue items (or
  steps document pages when single item), `Space` toggles media play/pause (or closes non-media
  preview), `Enter` runs primary Copy/Paste, `Ctrl+C` copies, `Ctrl +/-/0` zooms.
- Resource discipline: isolated per-session `BoundedPreviewCache`; closing or switching items
  immediately stops media playback, cancels in-flight async parsing, wipes archive secrets,
  and clears session cache without evicting Orbit/Library thumbnails.
- Reuses existing `PreviewRegistry` + `preview_renderers` (PDF/Audio/Video/Office/Image/Color/
  Code/Collection/Text/Fallback) and idempotently registers read-only cancellable native GTK4
  ZIP, Folder, and CSV renderers.
"""

from __future__ import annotations

import csv
import ctypes
import io
import os
import threading
import zipfile
import zlib
from dataclasses import dataclass
from enum import Enum
from pathlib import Path
from typing import Callable, Optional

from gi.repository import Graphene, Gsk, Pango

from ..api import ClipboardStore
from ..capabilities import Gdk, Gio, GLib, Gtk
from ..models import ClipboardItem, Formatters
from ..platform_window import PlatformOrbitWindowHelper, X11Helper, _XEvent
from ..preview_registry import (
    BoundedPreviewCache,
    PreviewContext,
    PreviewItem,
    PreviewKind,
    PreviewRegistry,
    PreviewRendererView,
)
from ..preview_renderers.helpers import (
    make_pill_button,
    make_renderer_toolbar,
    open_file_external,
)
from ..preview_renderers.image_color_renderer import ColorRendererView
from ..preview_renderers.media_renderer import AudioRendererView
from ..theme import CssThemeManager, LumenPalette, current_palette
from .glyphs import V15GlyphWidget, V15Glyphs
from .identity import ContentIdentity, V15ContentIdentityRegistry, V15SourceAttribution
from .materials import append_rounded_border, append_rounded_shadow, make_rounded_rect
from .tokens import ColorRGBA, V15Color, V15CubicBezier, V15Motion, V15ShadowSpec, V15Tokens


# ---------------------------------------------------------------------------
# Invocation Source & Exact Peek Modal Visual Tokens
# ---------------------------------------------------------------------------


class V15QuickLookSource(Enum):
    """Caller surface controlling primary footer action label and focus restoration."""

    LIBRARY = "library"
    ORBIT = "orbit"
    LOCAL = "local"


@dataclass(frozen=True)
class V15QuickLookPalette:
    is_dark: bool
    surface: ColorRGBA
    base: ColorRGBA
    line: ColorRGBA
    ink: ColorRGBA
    muted: ColorRGBA
    card_rim_border: ColorRGBA
    secondary_hover_bg: ColorRGBA
    primary_bg: ColorRGBA
    primary_hover_bg: ColorRGBA
    primary_success_bg: ColorRGBA
    primary_error_bg: ColorRGBA
    nav_hover_bg: ColorRGBA
    nav_active_fg: ColorRGBA
    danger: ColorRGBA


class V15QuickLookTokens:
    """Verbatim V15 Peek Modal visual, layout, and motion tokens."""

    LIGHT = V15QuickLookPalette(
        is_dark=False,
        surface=V15Color.hex("#f9fafc"),
        base=V15Color.hex("#f5f7fb"),
        line=V15Color.hex("#e6ebf2"),
        ink=V15Color.hex("#17243a"),
        muted=V15Color.hex("#738198"),
        card_rim_border=V15Color.hex("#dce3ef"),
        secondary_hover_bg=V15Color.hex("#dce6f43d"),
        primary_bg=V15Color.hex("#5279df"),
        primary_hover_bg=V15Color.hex("#3e65cf"),
        primary_success_bg=V15Color.hex("#2f8f63"),
        primary_error_bg=V15Color.hex("#b34759"),
        nav_hover_bg=V15Color.hex("#8192bf20"),
        nav_active_fg=V15Color.hex("#5273cf"),
        danger=V15Color.hex("#b34759"),
    )

    DARK = V15QuickLookPalette(
        is_dark=True,
        surface=V15Color.hex("#171b25"),
        base=V15Color.hex("#141e2d"),
        line=V15Color.hex("#2c3c52"),
        ink=V15Color.hex("#e9edf7"),
        muted=V15Color.hex("#91a1bc"),
        card_rim_border=V15Color.hex("#ffffff1c"),
        secondary_hover_bg=V15Color.hex("#ffffff14"),
        primary_bg=V15Color.hex("#5279df"),
        primary_hover_bg=V15Color.hex("#3e65cf"),
        primary_success_bg=V15Color.hex("#2f8f63"),
        primary_error_bg=V15Color.hex("#b34759"),
        nav_hover_bg=V15Color.hex("#8192bf24"),
        nav_active_fg=V15Color.hex("#92a7ff"),
        danger=V15Color.hex("#f0a0ab"),
    )

    @classmethod
    def palette(cls, is_dark: bool) -> V15QuickLookPalette:
        return cls.DARK if is_dark else cls.LIGHT

    # Outer modal card geometry
    DEFAULT_WIDTH: int = 640
    DEFAULT_HEIGHT: int = 560
    MIN_WIDTH: int = 420
    MIN_HEIGHT: int = 286  # CHROME_VERTICAL_OVERHEAD(151) + CONTENT_MIN_HEIGHT(135)
    MAX_SCREEN_WIDTH_RATIO: float = 0.90
    MAX_SCREEN_HEIGHT_RATIO: float = 0.78  # Stay under GNOME Mutter's ~80% auto-maximize threshold
    CARD_CORNER_RADIUS: float = 19.0
    CARD_PADDING: int = 23

    # Title row (`h2` 20px / -0.04em / margin 0 0 15 + optional `‹ n / m ›`)
    TITLE_ROW_HEIGHT: int = 32
    TITLE_FONT_SIZE: float = 20.0
    TITLE_LETTER_SPACING_PX: float = -0.80  # -0.04em * 20px
    TITLE_BOTTOM_MARGIN: int = 15
    NAV_HIT_SIZE: int = 32
    NAV_GLYPH_SIZE: float = 18.0
    NAV_CORNER_RADIUS: float = 9.0
    NAV_GAP: int = 4

    # Content well (`.detail-preview`: bg var(--base), radius 12, padding 14, min-height 135..409)
    CONTENT_CORNER_RADIUS: float = 12.0
    CONTENT_PADDING: int = 14
    CONTENT_MIN_HEIGHT: int = 135
    CONTENT_COMPACT_HEIGHT: int = 240
    CONTENT_RICH_HEIGHT: int = 409  # CHROME_VERTICAL_OVERHEAD(151) + 409 = 560px default height

    # Bottom status & action bar (43px height + 关闭 secondary + 复制/粘贴 primary)
    FOOTER_TOP_MARGIN: int = 15
    FOOTER_HEIGHT: int = 43
    FOOTER_ACTIONS_GAP: int = 8
    ACTION_BUTTON_MIN_HEIGHT: int = 34

    CHROME_VERTICAL_OVERHEAD: int = (
        CARD_PADDING * 2
        + TITLE_ROW_HEIGHT
        + TITLE_BOTTOM_MARGIN
        + FOOTER_TOP_MARGIN
        + FOOTER_HEIGHT
    )  # 151px

    # Secondary button (`.secondary`: padding 9 12, radius 9, 12px)
    SECONDARY_PAD_V: float = 9.0
    SECONDARY_PAD_H: float = 12.0
    SECONDARY_CORNER_RADIUS: float = 9.0
    SECONDARY_FONT_SIZE: float = 12.0

    # Primary button (`.primary`: #5279df, white text, padding 9 14, radius 10, 12/600)
    PRIMARY_PAD_V: float = 9.0
    PRIMARY_PAD_H: float = 14.0
    PRIMARY_CORNER_RADIUS: float = 10.0
    PRIMARY_FONT_SIZE: float = 12.0
    PRIMARY_GLYPH_SIZE: float = 15.0
    PRIMARY_GAP: float = 7.0
    PRIMARY_SHADOW = V15ShadowSpec(0.0, 4.0, 10.0, V15Color.hex("#5379de25"))
    PRIMARY_HOVER_SHADOW = V15ShadowSpec(0.0, 7.0, 18.0, V15Color.hex("#5379de40"))

    FOCUS_RING_COLOR = V15Color.hex("#6c9eff")

    # Motion timings
    ENTER_DURATION_S: float = 0.22
    EXIT_DURATION_S: float = 0.16
    SWITCH_DURATION_S: float = 0.18
    MOTION_CURVE = V15CubicBezier(0.20, 0.80, 0.20, 1.00)
    COPY_CONFIRMED_MS: int = 1100
    ORBIT_PASTE_DISMISS_MS: int = 200
    ERROR_DISPLAY_MS: int = 4200


# ---------------------------------------------------------------------------
# Scoped V15 Quick Look CSS Provider (`.v15-ql-*` only; native GTK4 CSD shadow)
# ---------------------------------------------------------------------------

_V15_QL_CSS = f"""
window.v15-ql-window,
window.v15-ql-window.background {{
  font-family: {V15Tokens.PlatformGNOME.FONT_FAMILY};
  font-size: 13px;
  color: #17243a;
  background-color: #f9fafc;
  background-image: none;
  border-radius: 19px;
  border: 1px solid #dce3ef;
}}

window.v15-ql-window.v15-dark,
window.v15-ql-window.background.v15-dark {{
  color: #e9edf7;
  background-color: #171b25;
  border-color: rgba(255, 255, 255, 0.11);
}}

window.v15-ql-window.solid-csd {{
  border-radius: 0px;
}}

.v15-ql-card {{
  background-color: #f9fafc;
  border-radius: 19px;
}}

.v15-dark .v15-ql-card {{
  background-color: #171b25;
}}

.v15-ql-title {{
  font-family: {V15Tokens.PlatformGNOME.FONT_FAMILY};
  font-size: 20px;
  font-weight: 600;
  letter-spacing: -0.8px;
  color: #17243a;
}}

.v15-dark .v15-ql-title {{
  color: #e9edf7;
}}

.v15-ql-counter {{
  font-size: 12px;
  font-weight: 500;
  font-feature-settings: "tnum" 1;
  color: #738198;
}}

.v15-dark .v15-ql-counter {{
  color: #91a1bc;
}}

.v15-ql-well {{
  background-color: #f5f7fb;
  border: 1px solid #e6ebf2;
  border-radius: 12px;
  color: #17243a;
}}

.v15-dark .v15-ql-well {{
  background-color: #141e2d;
  border-color: #2c3c52;
  color: #e9edf7;
}}

/* Seamless blending of embedded `preview_renderers` inside the `var(--base)` well */
.v15-ql-well .lumen-renderer-toolbar {{
  background-color: transparent;
  border-bottom: 1px solid #e6ebf2;
  padding: 2px 4px 8px 4px;
  min-height: 30px;
}}

.v15-dark .v15-ql-well .lumen-renderer-toolbar {{
  background-color: transparent;
  border-bottom-color: #2c3c52;
}}

.v15-ql-well .lumen-renderer-toolbar.lumen-code-toolbar {{
  background-color: #202a3c;
  border-bottom: 1px solid rgba(255, 255, 255, 0.10);
  border-radius: 8px 8px 0px 0px;
  padding: 6px 10px;
  color: #dbe6f9;
}}

.v15-ql-well scrolledwindow {{
  background-color: transparent;
}}

.v15-ql-well textview,
.v15-ql-well textview text {{
  background-color: transparent;
  color: #17243a;
}}

.v15-dark .v15-ql-well textview,
.v15-dark .v15-ql-well textview text {{
  background-color: transparent;
  color: #e9edf7;
}}

.v15-ql-well textview.lumen-code-surface,
.v15-ql-well textview.lumen-code-surface text {{
  background-color: #151c2c;
  color: #dbe6f9;
  font-family: {V15Tokens.PlatformGNOME.MONO_FONT_FAMILY};
}}

.v15-ql-well textview.lumen-code-gutter,
.v15-ql-well textview.lumen-code-gutter text {{
  background-color: #111826;
  color: #697a94;
  font-family: {V15Tokens.PlatformGNOME.MONO_FONT_FAMILY};
}}

.v15-ql-well scrolledwindow scrollbar slider {{
  min-width: 5px;
  min-height: 5px;
  border-radius: 99px;
  background-color: rgba(130, 146, 174, 0.34);
}}

.v15-ql-well scrolledwindow scrollbar slider:hover {{
  background-color: rgba(130, 146, 174, 0.56);
}}

.v15-ql-status {{
  font-size: 11.5px;
  font-weight: 400;
  font-feature-settings: "tnum" 1;
  color: #738198;
}}

.v15-dark .v15-ql-status {{
  color: #91a1bc;
}}

.v15-ql-status-error {{
  font-size: 11.5px;
  font-weight: 500;
  color: #b34759;
}}

.v15-dark .v15-ql-status-error {{
  color: #f0a0ab;
}}

/* Native ZIP / Folder / CSV extra renderer styles (zero left accent bars) */
.v15-ql-entry-row {{
  background: transparent;
  border: 1px solid transparent;
  border-radius: 8px;
  padding: 6px 8px;
  box-shadow: none;
  background-image: none;
}}

.v15-ql-entry-row:hover {{
  background-color: rgba(129, 146, 191, 0.12);
}}

.v15-ql-entry-row.v15-ql-entry-selected {{
  background-color: rgba(82, 121, 223, 0.14);
  border-color: rgba(82, 121, 223, 0.36);
}}

.v15-dark .v15-ql-entry-row.v15-ql-entry-selected {{
  background-color: rgba(146, 167, 255, 0.18);
  border-color: rgba(146, 167, 255, 0.38);
}}

.v15-ql-entry-name {{
  font-size: 12px;
  font-weight: 500;
  color: #17243a;
}}

.v15-dark .v15-ql-entry-name {{
  color: #e9edf7;
}}

.v15-ql-entry-meta {{
  font-size: 11px;
  font-feature-settings: "tnum" 1;
  color: #738198;
}}

.v15-dark .v15-ql-entry-meta {{
  color: #91a1bc;
}}

.v15-ql-member-pane {{
  background-color: #ffffff;
  border: 1px solid #e6ebf2;
  border-radius: 9px;
  padding: 8px 10px;
}}

.v15-dark .v15-ql-member-pane {{
  background-color: #1b2537;
  border-color: #2c3c52;
}}

.v15-ql-mono {{
  font-family: {V15Tokens.PlatformGNOME.MONO_FONT_FAMILY};
  font-size: 11.5px;
}}

.v15-ql-pwd-entry {{
  background-color: #ffffff;
  color: #17243a;
  border: 1px solid #d2dbe8;
  border-radius: 8px;
  padding: 4px 9px;
  min-height: 28px;
  font-size: 12px;
}}

.v15-dark .v15-ql-pwd-entry {{
  background-color: #141e2d;
  color: #e9edf7;
  border-color: #364761;
}}

.v15-ql-csv-hdr {{
  background-color: #eaeff8;
  color: #17243a;
  font-size: 11.5px;
  font-weight: 600;
  padding: 5px 8px;
  border: 1px solid #dde4f0;
}}

.v15-dark .v15-ql-csv-hdr {{
  background-color: #1e2b40;
  color: #e9edf7;
  border-color: #2c3c52;
}}

.v15-ql-csv-cell {{
  background-color: #ffffff;
  color: #17243a;
  font-size: 11.5px;
  font-feature-settings: "tnum" 1;
  padding: 4px 8px;
  border: 1px solid #e6ebf2;
}}

.v15-dark .v15-ql-csv-cell {{
  background-color: #172132;
  color: #dbe6f9;
  border-color: #26354a;
}}
"""


class V15QuickLookCssProvider:
    """Scoped GTK4 CSS provider for `V15QuickLookWindow`."""

    _installed: bool = False
    _provider: Optional[Gtk.CssProvider] = None

    @classmethod
    def ensure_installed(cls) -> None:
        if cls._installed:
            return
        display = Gdk.Display.get_default()
        if display is None:
            return
        provider = Gtk.CssProvider()
        if hasattr(provider, "load_from_string"):
            provider.load_from_string(_V15_QL_CSS)
        else:
            provider.load_from_data(_V15_QL_CSS.encode("utf-8"))
        Gtk.StyleContext.add_provider_for_display(
            display,
            provider,
            Gtk.STYLE_PROVIDER_PRIORITY_APPLICATION + 12,
        )
        cls._provider = provider
        cls._installed = True


# ---------------------------------------------------------------------------
# Pure GSK Quick Look Interactive Controls (Immune to GTK/Adwaita Overrides)
# ---------------------------------------------------------------------------


class _V15QLNavIconButton(Gtk.Widget):
    """Exact `32×32` pager chevron button (`18×18` GSK glyph, `9px` radius)."""

    def __init__(
        self,
        glyph: str,
        *,
        tooltip: str,
        accessible_name: str,
        on_click: Optional[Callable[[], None]] = None,
    ) -> None:
        super().__init__()
        self._glyph = glyph
        self.on_click = on_click
        self._is_dark = V15Motion.is_dark_theme()
        self._hovered = False
        self._pressed = False
        self._enabled = True

        s = V15QuickLookTokens.NAV_HIT_SIZE
        self.set_size_request(s, s)
        self.set_halign(Gtk.Align.CENTER)
        self.set_valign(Gtk.Align.CENTER)
        self.set_focusable(True)
        self.set_accessible_role(Gtk.AccessibleRole.BUTTON)
        self.set_tooltip_text(tooltip)
        self.update_property([Gtk.AccessibleProperty.LABEL], [accessible_name])
        self.set_cursor(Gdk.Cursor.new_from_name("pointer", None))

        motion = Gtk.EventControllerMotion.new()
        motion.connect("enter", self._on_enter)
        motion.connect("leave", self._on_leave)
        self.add_controller(motion)

        click = Gtk.GestureClick.new()
        click.set_button(1)
        click.connect("pressed", self._on_pressed)
        click.connect("released", self._on_released)
        click.connect("stopped", self._on_stopped)
        self.add_controller(click)

        key_ctrl = Gtk.EventControllerKey.new()
        key_ctrl.connect("key-pressed", self._on_key_pressed)
        self.add_controller(key_ctrl)

        self.connect("notify::has-focus", lambda *_: self.queue_draw())

    def do_measure(self, orientation: Gtk.Orientation, for_size: int) -> tuple[int, int, int, int]:
        s = V15QuickLookTokens.NAV_HIT_SIZE
        return (s, s, -1, -1)

    def set_enabled(self, enabled: bool) -> None:
        nxt = bool(enabled)
        self._enabled = nxt
        self.set_sensitive(nxt)
        self.set_focusable(nxt)
        self.set_cursor(Gdk.Cursor.new_from_name("pointer" if nxt else "default", None))
        if not nxt:
            self._hovered = False
            self._pressed = False
        self.queue_draw()

    def apply_theme(self, is_dark: bool) -> None:
        self._is_dark = bool(is_dark)
        self.queue_draw()

    def _on_enter(self, *_args: object) -> None:
        if self._enabled:
            self._hovered = True
            self.queue_draw()

    def _on_leave(self, *_args: object) -> None:
        self._hovered = False
        self._pressed = False
        self.queue_draw()

    def _on_pressed(self, *_args: object) -> None:
        if self._enabled:
            self._pressed = True
            self.queue_draw()

    def _on_released(self, _g: Gtk.GestureClick, _n: int, x: float, y: float) -> None:
        was = self._pressed
        self._pressed = False
        self.queue_draw()
        if was and self._enabled and -4 <= x <= self.get_width() + 4 and -4 <= y <= self.get_height() + 4:
            if self.on_click is not None:
                self.on_click()

    def _on_stopped(self, *_args: object) -> None:
        if self._pressed:
            self._pressed = False
            self.queue_draw()

    def _on_key_pressed(
        self,
        _ctrl: Gtk.EventControllerKey,
        keyval: int,
        _kc: int,
        _state: Gdk.ModifierType,
    ) -> bool:
        if self._enabled and keyval in (Gdk.KEY_Return, Gdk.KEY_KP_Enter, Gdk.KEY_space):
            if self.on_click is not None:
                self.on_click()
            return True
        return False

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 4.0 or h < 4.0:
            return
        p = V15QuickLookTokens.palette(self._is_dark)
        r = V15QuickLookTokens.NAV_CORNER_RADIUS

        snapshot.save()
        if self._pressed and self._enabled:
            cx, cy = w * 0.5, h * 0.5
            snapshot.translate(Graphene.Point().init(cx, cy))
            snapshot.scale(0.91, 0.91)
            snapshot.translate(Graphene.Point().init(-cx, -cy))

        if self._enabled and self._hovered:
            rr = make_rounded_rect(0.0, 0.0, w, h, r)
            snapshot.push_rounded_clip(rr)
            snapshot.append_color(p.nav_hover_bg.to_gdk(), Graphene.Rect().init(0.0, 0.0, w, h))
            snapshot.pop()

        if self.has_visible_focus():
            append_rounded_border(snapshot, 0.5, 0.5, w - 1.0, h - 1.0, r, 2.0, V15QuickLookTokens.FOCUS_RING_COLOR)

        if not self._enabled:
            fg = p.muted.scaled_alpha(0.35)
        elif self._hovered:
            fg = p.nav_active_fg
        else:
            fg = p.muted

        gs = V15QuickLookTokens.NAV_GLYPH_SIZE
        snapshot.translate(Graphene.Point().init((w - gs) * 0.5, (h - gs) * 0.5))
        V15Glyphs.append_action(snapshot, self._glyph, size=gs, color=fg, stroke_width=1.65)
        snapshot.restore()


class _V15QLSecondaryButton(Gtk.Widget):
    """Exact `.secondary` button (`var(--surface)`, `1px var(--line)`, `padding 9 12`, radius `9`, `12px`)."""

    def __init__(
        self,
        title: str,
        *,
        tooltip: str = "",
        accessible_name: str = "",
        on_click: Optional[Callable[[], None]] = None,
    ) -> None:
        super().__init__()
        self._title = title
        self.on_click = on_click
        self._is_dark = V15Motion.is_dark_theme()
        self._hovered = False
        self._pressed = False

        self.set_halign(Gtk.Align.END)
        self.set_valign(Gtk.Align.CENTER)
        self.set_focusable(True)
        self.set_accessible_role(Gtk.AccessibleRole.BUTTON)
        if tooltip:
            self.set_tooltip_text(tooltip)
        self.update_property([Gtk.AccessibleProperty.LABEL], [accessible_name or title])
        self.set_cursor(Gdk.Cursor.new_from_name("pointer", None))

        motion = Gtk.EventControllerMotion.new()
        motion.connect("enter", self._on_enter)
        motion.connect("leave", self._on_leave)
        self.add_controller(motion)

        click = Gtk.GestureClick.new()
        click.set_button(1)
        click.connect("pressed", self._on_pressed)
        click.connect("released", self._on_released)
        click.connect("stopped", self._on_stopped)
        self.add_controller(click)

        key_ctrl = Gtk.EventControllerKey.new()
        key_ctrl.connect("key-pressed", self._on_key_pressed)
        self.add_controller(key_ctrl)

        self.connect("notify::has-focus", lambda *_: self.queue_draw())

    def _measure_text(self) -> tuple[float, float]:
        layout = Pango.Layout.new(self.get_pango_context())
        desc = Pango.FontDescription.from_string(f"Sans Medium {V15QuickLookTokens.SECONDARY_FONT_SIZE:.1f}px")
        layout.set_font_description(desc)
        layout.set_text(self._title, -1)
        _, log = layout.get_pixel_extents()
        return float(max(1, log.width)), float(max(1, log.height))

    def do_measure(self, orientation: Gtk.Orientation, for_size: int) -> tuple[int, int, int, int]:
        tw, th = self._measure_text()
        if orientation == Gtk.Orientation.HORIZONTAL:
            w = max(56, int(round(tw + V15QuickLookTokens.SECONDARY_PAD_H * 2.0)))
            return (w, w, -1, -1)
        h = max(V15QuickLookTokens.ACTION_BUTTON_MIN_HEIGHT, int(round(th + V15QuickLookTokens.SECONDARY_PAD_V * 2.0)))
        return (h, h, -1, -1)

    def apply_theme(self, is_dark: bool) -> None:
        self._is_dark = bool(is_dark)
        self.queue_draw()

    def _on_enter(self, *_args: object) -> None:
        self._hovered = True
        self.queue_draw()

    def _on_leave(self, *_args: object) -> None:
        self._hovered = False
        self._pressed = False
        self.queue_draw()

    def _on_pressed(self, *_args: object) -> None:
        self._pressed = True
        self.queue_draw()

    def _on_released(self, _g: Gtk.GestureClick, _n: int, x: float, y: float) -> None:
        was = self._pressed
        self._pressed = False
        self.queue_draw()
        if was and -4 <= x <= self.get_width() + 4 and -4 <= y <= self.get_height() + 4:
            if self.on_click is not None:
                self.on_click()

    def _on_stopped(self, *_args: object) -> None:
        if self._pressed:
            self._pressed = False
            self.queue_draw()

    def _on_key_pressed(
        self,
        _ctrl: Gtk.EventControllerKey,
        keyval: int,
        _kc: int,
        _state: Gdk.ModifierType,
    ) -> bool:
        if keyval in (Gdk.KEY_Return, Gdk.KEY_KP_Enter, Gdk.KEY_space):
            if self.on_click is not None:
                self.on_click()
            return True
        return False

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 8.0 or h < 8.0:
            return
        p = V15QuickLookTokens.palette(self._is_dark)
        r = V15QuickLookTokens.SECONDARY_CORNER_RADIUS

        snapshot.save()
        if self._pressed:
            cx, cy = w * 0.5, h * 0.5
            snapshot.translate(Graphene.Point().init(cx, cy))
            snapshot.scale(0.95, 0.95)
            snapshot.translate(Graphene.Point().init(-cx, -cy))

        rr = make_rounded_rect(0.0, 0.0, w, h, r)
        rect = Graphene.Rect().init(0.0, 0.0, w, h)
        snapshot.push_rounded_clip(rr)
        bg = p.secondary_hover_bg if self._hovered else p.surface
        snapshot.append_color(bg.to_gdk(), rect)
        snapshot.pop()

        append_rounded_border(snapshot, 0.5, 0.5, w - 1.0, h - 1.0, r, 1.0, p.line)
        if self.has_visible_focus():
            append_rounded_border(snapshot, -1.0, -1.0, w + 2.0, h + 2.0, r + 1.0, 2.0, V15QuickLookTokens.FOCUS_RING_COLOR)

        layout = Pango.Layout.new(self.get_pango_context())
        desc = Pango.FontDescription.from_string(f"Sans Medium {V15QuickLookTokens.SECONDARY_FONT_SIZE:.1f}px")
        layout.set_font_description(desc)
        layout.set_text(self._title, -1)
        _, log = layout.get_pixel_extents()

        tx = (w - float(log.width)) * 0.5 - float(log.x)
        ty = (h - float(log.height)) * 0.5 - float(log.y)
        snapshot.translate(Graphene.Point().init(tx, ty))
        snapshot.append_layout(layout, p.ink.to_gdk())
        snapshot.restore()


class _V15QLPrimaryButton(Gtk.Widget):
    """Exact `.primary` CTA (`#5279df`, white text, `padding 9 14`, radius `10`, `12/600`)."""

    def __init__(
        self,
        title: str = "复制",
        *,
        glyph: str = "copy",
        tooltip: str = "复制到剪贴板 (Enter)",
        on_click: Optional[Callable[[], None]] = None,
    ) -> None:
        super().__init__()
        self._title = title
        self._glyph = glyph
        self._state = "idle"  # "idle" | "confirmed" | "error"
        self.on_click = on_click
        self._is_dark = V15Motion.is_dark_theme()
        self._hovered = False
        self._pressed = False

        self.set_overflow(Gtk.Overflow.VISIBLE)
        self.set_halign(Gtk.Align.END)
        self.set_valign(Gtk.Align.CENTER)
        self.set_focusable(True)
        self.set_accessible_role(Gtk.AccessibleRole.BUTTON)
        self.set_tooltip_text(tooltip)
        self.update_property([Gtk.AccessibleProperty.LABEL], [title])
        self.set_cursor(Gdk.Cursor.new_from_name("pointer", None))

        motion = Gtk.EventControllerMotion.new()
        motion.connect("enter", self._on_enter)
        motion.connect("leave", self._on_leave)
        self.add_controller(motion)

        click = Gtk.GestureClick.new()
        click.set_button(1)
        click.connect("pressed", self._on_pressed)
        click.connect("released", self._on_released)
        click.connect("stopped", self._on_stopped)
        self.add_controller(click)

        key_ctrl = Gtk.EventControllerKey.new()
        key_ctrl.connect("key-pressed", self._on_key_pressed)
        self.add_controller(key_ctrl)

        self.connect("notify::has-focus", lambda *_: self.queue_draw())

    def _measure_text(self) -> tuple[float, float]:
        layout = Pango.Layout.new(self.get_pango_context())
        desc = Pango.FontDescription.from_string(f"Sans Semi-Bold {V15QuickLookTokens.PRIMARY_FONT_SIZE:.1f}px")
        layout.set_font_description(desc)
        layout.set_text(self._title, -1)
        _, log = layout.get_pixel_extents()
        return float(max(1, log.width)), float(max(1, log.height))

    def do_measure(self, orientation: Gtk.Orientation, for_size: int) -> tuple[int, int, int, int]:
        tw, th = self._measure_text()
        if orientation == Gtk.Orientation.HORIZONTAL:
            w = max(
                76,
                int(
                    round(
                        V15QuickLookTokens.PRIMARY_PAD_H * 2.0
                        + V15QuickLookTokens.PRIMARY_GLYPH_SIZE
                        + V15QuickLookTokens.PRIMARY_GAP
                        + tw
                    )
                ),
            )
            return (w, w, -1, -1)
        h = max(V15QuickLookTokens.ACTION_BUTTON_MIN_HEIGHT, int(round(th + V15QuickLookTokens.PRIMARY_PAD_V * 2.0)))
        return (h, h, -1, -1)

    def configure(self, *, title: str, glyph: str, state: str = "idle", tooltip: Optional[str] = None) -> None:
        size_changed = self._title != title
        self._title = title
        self._glyph = glyph
        self._state = state
        self.update_property([Gtk.AccessibleProperty.LABEL], [title])
        if tooltip is not None:
            self.set_tooltip_text(tooltip)
        if size_changed:
            self.queue_resize()
        self.queue_draw()

    def apply_theme(self, is_dark: bool) -> None:
        self._is_dark = bool(is_dark)
        self.queue_draw()

    def _on_enter(self, *_args: object) -> None:
        self._hovered = True
        self.queue_draw()

    def _on_leave(self, *_args: object) -> None:
        self._hovered = False
        self._pressed = False
        self.queue_draw()

    def _on_pressed(self, *_args: object) -> None:
        self._pressed = True
        self.queue_draw()

    def _on_released(self, _g: Gtk.GestureClick, _n: int, x: float, y: float) -> None:
        was = self._pressed
        self._pressed = False
        self.queue_draw()
        if was and -4 <= x <= self.get_width() + 4 and -4 <= y <= self.get_height() + 4:
            if self.on_click is not None:
                self.on_click()

    def _on_stopped(self, *_args: object) -> None:
        if self._pressed:
            self._pressed = False
            self.queue_draw()

    def _on_key_pressed(
        self,
        _ctrl: Gtk.EventControllerKey,
        keyval: int,
        _kc: int,
        _state: Gdk.ModifierType,
    ) -> bool:
        if keyval in (Gdk.KEY_Return, Gdk.KEY_KP_Enter, Gdk.KEY_space):
            if self.on_click is not None:
                self.on_click()
            return True
        return False

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 10.0 or h < 10.0:
            return
        p = V15QuickLookTokens.palette(self._is_dark)
        r = V15QuickLookTokens.PRIMARY_CORNER_RADIUS

        if self._state == "confirmed":
            fill = p.primary_success_bg
            shadow = V15ShadowSpec(0.0, 4.0, 12.0, p.primary_success_bg.scaled_alpha(0.30))
        elif self._state == "error":
            fill = p.primary_error_bg
            shadow = V15ShadowSpec(0.0, 4.0, 12.0, p.primary_error_bg.scaled_alpha(0.30))
        else:
            fill = p.primary_hover_bg if self._hovered else p.primary_bg
            shadow = V15QuickLookTokens.PRIMARY_HOVER_SHADOW if self._hovered else V15QuickLookTokens.PRIMARY_SHADOW

        snapshot.save()
        if self._pressed:
            cx, cy = w * 0.5, h * 0.5
            snapshot.translate(Graphene.Point().init(cx, cy))
            snapshot.scale(0.95, 0.95)
            snapshot.translate(Graphene.Point().init(-cx, -cy))

        append_rounded_shadow(snapshot, 0.0, 0.0, w, h, r, shadow)
        rr = make_rounded_rect(0.0, 0.0, w, h, r)
        snapshot.push_rounded_clip(rr)
        snapshot.append_color(fill.to_gdk(), Graphene.Rect().init(0.0, 0.0, w, h))
        snapshot.pop()

        if self.has_visible_focus():
            append_rounded_border(snapshot, -1.0, -1.0, w + 2.0, h + 2.0, r + 1.0, 2.0, V15QuickLookTokens.FOCUS_RING_COLOR)

        white = ColorRGBA(1.0, 1.0, 1.0, 1.0)
        layout = Pango.Layout.new(self.get_pango_context())
        desc = Pango.FontDescription.from_string(f"Sans Semi-Bold {V15QuickLookTokens.PRIMARY_FONT_SIZE:.1f}px")
        layout.set_font_description(desc)
        layout.set_text(self._title, -1)
        _, log = layout.get_pixel_extents()

        gs = V15QuickLookTokens.PRIMARY_GLYPH_SIZE
        gap = V15QuickLookTokens.PRIMARY_GAP
        content_w = gs + gap + float(log.width)
        start_x = (w - content_w) * 0.5

        snapshot.save()
        snapshot.translate(Graphene.Point().init(start_x, (h - gs) * 0.5))
        V15Glyphs.append_action(snapshot, self._glyph, size=gs, color=white, stroke_width=1.75)
        snapshot.restore()

        snapshot.save()
        snapshot.translate(
            Graphene.Point().init(
                start_x + gs + gap - float(log.x),
                (h - float(log.height)) * 0.5 - float(log.y),
            )
        )
        snapshot.append_layout(layout, white.to_gdk())
        snapshot.restore()

        snapshot.restore()


# ---------------------------------------------------------------------------
# Additional Native GTK4 Renderers (ZIP, Folder, CSV) Registered into Registry
# ---------------------------------------------------------------------------

_V15_EXTRA_RENDERERS_REGISTERED = False

_MAX_ZIP_FILE_BYTES = 64 * 1024 * 1024  # README §7.0: 64 MiB archive limit
_MAX_ZIP_ENTRIES = 2000                 # README §7.0: 2,000 entries display cap
_MAX_ZIP_MEMBER_BYTES = 1024 * 1024     # README §7.0: 1 MiB member read cap
_MAX_ZIP_TEXT_CHARS = 12000             # README §7.0: 12,000 char text preview cap
_MAX_FOLDER_ENTRIES = 500
_MAX_CSV_BYTES = 1024 * 1024
_MAX_CSV_ROWS = 250                     # README §7.0: 250 CSV rows
_MAX_CSV_COLS = 40


def _resolve_candidate_path(item: PreviewItem) -> Optional[str]:
    if item.local_path and item.local_path.strip():
        return item.local_path.strip()
    if item.clipboard_item is not None and item.clipboard_item.primary_file_path:
        return item.clipboard_item.primary_file_path.strip()
    return None


def _is_folder_item(item: PreviewItem) -> bool:
    path = _resolve_candidate_path(item)
    if not path:
        return False
    return path.endswith("/") or os.path.isdir(path)


def _is_zip_item(item: PreviewItem) -> bool:
    path = _resolve_candidate_path(item)
    if not path:
        return False
    return Path(path).suffix.lower() == ".zip"


def _is_csv_item(item: PreviewItem) -> bool:
    path = _resolve_candidate_path(item)
    if not path:
        return False
    return Path(path).suffix.lower() in (".csv", ".tsv")


def _zip_info_uses_aes(info: zipfile.ZipInfo) -> bool:
    if info.compress_type == 99:
        return True
    extra = info.extra or b""
    idx = 0
    while idx + 4 <= len(extra):
        header_id = int.from_bytes(extra[idx : idx + 2], "little")
        data_len = int.from_bytes(extra[idx + 2 : idx + 4], "little")
        if header_id == 0x9901:
            return True
        idx += 4 + data_len
    return False


def _sanitize_archive_member_path(raw: str) -> str:
    norm = raw.replace("\\", "/")
    parts = [seg for seg in norm.split("/") if seg not in ("", ".", "..")]
    return "/".join(parts) or raw


@dataclass(frozen=True)
class _ZipEntryRow:
    raw_name: str
    display_name: str
    is_dir: bool
    file_size: int
    encrypted: bool
    is_aes: bool


class _V15ZipPreviewView(PreviewRendererView):
    """Read-only, cancellable ZIP archive directory & member previewer (README §7.0)."""

    def __init__(self) -> None:
        super().__init__()
        self._cancel_event = threading.Event()
        self._zip_path: Optional[str] = None
        self._temp_zip_path: Optional[str] = None
        self._entries: list[_ZipEntryRow] = []
        self._row_buttons: list[Gtk.Button] = []
        self._entry_glyphs: list[tuple[V15GlyphWidget, ContentIdentity]] = []
        self._selected_entry: Optional[_ZipEntryRow] = None
        self._session_password: Optional[bytes] = None
        self._active_member_text: Optional[str] = None
        self._is_dark = V15Motion.is_dark_theme()

        toolbar, self._info_label, right_box = make_renderer_toolbar()
        self._info_label.set_text("ZIP 压缩包")
        right_box.append(make_pill_button("外部打开", self._open_external))
        self.append(toolbar)

        self._body = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=8)
        self._body.set_hexpand(True)
        self._body.set_vexpand(True)
        self._body.set_margin_top(6)
        self.append(self._body)

        self._list_scroll = Gtk.ScrolledWindow()
        self._list_scroll.set_policy(Gtk.PolicyType.NEVER, Gtk.PolicyType.AUTOMATIC)
        self._list_scroll.set_propagate_natural_width(False)
        self._list_scroll.set_propagate_natural_height(False)
        self._list_scroll.set_hexpand(True)
        self._list_scroll.set_vexpand(True)

        self._list_box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=2)
        self._list_scroll.set_child(self._list_box)
        self._body.append(self._list_scroll)

        # Compact inline member preview + optional ZipCrypto password unlock row
        self._member_pane = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=6)
        self._member_pane.add_css_class("v15-ql-member-pane")
        self._member_pane.set_visible(False)

        self._member_header = Gtk.Label(label="")
        self._member_header.add_css_class("v15-ql-entry-meta")
        self._member_header.add_css_class("v15-ql-mono")
        self._member_header.set_xalign(0.0)
        self._member_header.set_ellipsize(Pango.EllipsizeMode.MIDDLE)
        self._member_pane.append(self._member_header)

        self._pwd_row = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=6)
        self._pwd_row.set_visible(False)
        self._pwd_entry = Gtk.PasswordEntry()
        self._pwd_entry.add_css_class("v15-ql-pwd-entry")
        self._pwd_entry.set_show_peek_icon(True)
        self._pwd_entry.set_hexpand(True)
        try:
            self._pwd_entry.set_property("placeholder-text", "输入 ZIP 解密密码（不保存）")
        except Exception:
            pass
        self._pwd_entry.connect("activate", lambda _e: self._unlock_selected_member())
        self._pwd_btn = make_pill_button("解锁", self._unlock_selected_member)
        self._pwd_row.append(self._pwd_entry)
        self._pwd_row.append(self._pwd_btn)
        self._member_pane.append(self._pwd_row)

        self._pwd_err_lbl = Gtk.Label(label="")
        self._pwd_err_lbl.add_css_class("v15-ql-status-error")
        self._pwd_err_lbl.set_xalign(0.0)
        self._pwd_err_lbl.set_wrap(True)
        self._pwd_err_lbl.set_visible(False)
        self._member_pane.append(self._pwd_err_lbl)

        self._member_scroll = Gtk.ScrolledWindow()
        self._member_scroll.set_policy(Gtk.PolicyType.AUTOMATIC, Gtk.PolicyType.AUTOMATIC)
        self._member_scroll.set_propagate_natural_width(False)
        self._member_scroll.set_propagate_natural_height(False)
        self._member_scroll.set_size_request(-1, 118)
        self._member_tv = Gtk.TextView()
        self._member_tv.set_editable(False)
        self._member_tv.set_monospace(True)
        self._member_tv.add_css_class("v15-ql-mono")
        self._member_tv.set_wrap_mode(Gtk.WrapMode.NONE)
        self._member_scroll.set_child(self._member_tv)
        self._member_pane.append(self._member_scroll)

        self._body.append(self._member_pane)

    def apply_theme(self, palette: LumenPalette) -> None:
        self._is_dark = bool(palette.is_dark)
        for widget, ident in self._entry_glyphs:
            widget.set_identity(ident, self._is_dark)

    def _clear_list(self) -> None:
        self._row_buttons.clear()
        self._entry_glyphs.clear()
        while True:
            child = self._list_box.get_first_child()
            if child is None:
                break
            self._list_box.remove(child)

    def _show_message(self, msg: str) -> None:
        self._clear_list()
        lbl = Gtk.Label(label=msg)
        lbl.add_css_class("v15-ql-entry-meta")
        lbl.set_wrap(True)
        lbl.set_halign(Gtk.Align.CENTER)
        lbl.set_valign(Gtk.Align.CENTER)
        lbl.set_vexpand(True)
        self._list_box.append(lbl)

    def load(self, item: PreviewItem, context: PreviewContext) -> None:
        self.teardown()
        super().load(item, context)
        self._cancel_event = threading.Event()
        gen = self.next_generation()
        self._is_dark = bool(context.palette.is_dark)
        self._info_label.set_text("正在读取 ZIP 目录…")
        self._member_pane.set_visible(False)
        self._show_message("正在读取压缩包中央目录…")

        if item.local_path and os.path.isfile(item.local_path):
            self._start_zip_scan(item.local_path, gen)
            return

        if item.clipboard_item is None:
            self._info_label.set_text("ZIP 压缩包不可用")
            self._show_message("本地压缩包文件不可用。")
            return

        def _ok(temp_path: str) -> None:
            if not self.is_current_generation(gen):
                return
            self._temp_zip_path = temp_path
            self._start_zip_scan(temp_path, gen)

        def _err(exc: Exception) -> None:
            if not self.is_current_generation(gen):
                return
            self._info_label.set_text("ZIP 加载失败")
            self._show_message(f"无法读取压缩包：{exc}")

        context.store.api.download_item_file_to_temp(
            item.clipboard_item.id,
            index=item.file_index or 0,
            suffix=".zip",
            on_success=_ok,
            on_error=_err,
        )

    def _start_zip_scan(self, path: str, gen: int) -> None:
        self._zip_path = path
        cancel = self._cancel_event

        def _worker() -> None:
            try:
                fsize = os.path.getsize(path)
                if fsize > _MAX_ZIP_FILE_BYTES:
                    GLib.idle_add(
                        self._finish_scan_error,
                        f"压缩包体积 ({Formatters.byte_count(fsize)}) 超出 64 MiB 预览安全上限。",
                        gen,
                    )
                    return
                entries: list[_ZipEntryRow] = []
                total_count = 0
                has_encrypted = False
                with zipfile.ZipFile(path, "r") as zf:
                    infos = zf.infolist()
                    total_count = len(infos)
                    for info in infos[:_MAX_ZIP_ENTRIES]:
                        if cancel.is_set():
                            return
                        enc = bool(info.flag_bits & 0x1)
                        if enc:
                            has_encrypted = True
                        entries.append(
                            _ZipEntryRow(
                                raw_name=info.filename,
                                display_name=_sanitize_archive_member_path(info.filename),
                                is_dir=info.is_dir(),
                                file_size=max(0, int(info.file_size)),
                                encrypted=enc,
                                is_aes=_zip_info_uses_aes(info) if enc else False,
                            )
                        )
                if cancel.is_set():
                    return
                GLib.idle_add(self._finish_scan_ok, entries, total_count, fsize, has_encrypted, gen)
            except Exception as exc:
                if not cancel.is_set():
                    GLib.idle_add(self._finish_scan_error, f"无法解析 ZIP 目录：{exc}", gen)

        threading.Thread(target=_worker, name="lumen-v15-zip", daemon=True).start()

    def _finish_scan_error(self, message: str, gen: int) -> bool:
        if not self.is_current_generation(gen):
            return False
        self._info_label.set_text("ZIP 压缩包")
        self._show_message(message)
        return False

    def _finish_scan_ok(
        self,
        entries: list[_ZipEntryRow],
        total_count: int,
        file_size: int,
        has_encrypted: bool,
        gen: int,
    ) -> bool:
        if not self.is_current_generation(gen):
            return False
        self._entries = entries
        lock_txt = " · 含加密成员" if has_encrypted else ""
        trunc_txt = f"（显示前 {len(entries)} 项）" if total_count > len(entries) else ""
        self._info_label.set_text(
            f"ZIP · {total_count} 项{trunc_txt} · {Formatters.byte_count(file_size)}{lock_txt}"
        )
        self._clear_list()
        if not entries:
            self._show_message("此压缩包为空。")
            return False

        registry = V15ContentIdentityRegistry.shared()
        for idx, entry in enumerate(entries):
            btn = Gtk.Button()
            btn.add_css_class("v15-ql-entry-row")
            row = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=8)
            row.set_hexpand(True)

            ident = registry.identity_for_file_path(entry.raw_name if entry.is_dir else entry.display_name)
            icon = V15GlyphWidget(size=16.0, identity=ident, is_dark=self._is_dark)
            self._entry_glyphs.append((icon, ident))
            row.append(icon)

            name_lbl = Gtk.Label(label=entry.display_name + ("/" if entry.is_dir else ""))
            name_lbl.add_css_class("v15-ql-entry-name")
            name_lbl.set_xalign(0.0)
            name_lbl.set_hexpand(True)
            name_lbl.set_ellipsize(Pango.EllipsizeMode.MIDDLE)
            row.append(name_lbl)

            if entry.encrypted:
                lock = V15GlyphWidget(
                    size=13.0,
                    action_name="lock",
                    color=V15Color.hex("#c6863d") if not self._is_dark else V15Color.hex("#ebb46c"),
                    stroke_width=1.7,
                )
                row.append(lock)

            meta_lbl = Gtk.Label(label="目录" if entry.is_dir else Formatters.byte_count(entry.file_size))
            meta_lbl.add_css_class("v15-ql-entry-meta")
            row.append(meta_lbl)

            btn.set_child(row)
            btn.connect("clicked", lambda _b, i=idx: self._select_entry(i))
            self._row_buttons.append(btn)
            self._list_box.append(btn)
        return False

    def _select_entry(self, idx: int) -> None:
        if not (0 <= idx < len(self._entries)):
            return
        entry = self._entries[idx]
        self._selected_entry = entry
        self._active_member_text = None
        for i, btn in enumerate(self._row_buttons):
            if i == idx:
                btn.add_css_class("v15-ql-entry-selected")
            else:
                btn.remove_css_class("v15-ql-entry-selected")

        self._member_pane.set_visible(True)
        self._pwd_err_lbl.set_visible(False)
        self._member_header.set_text(
            f"{entry.display_name} · {'目录' if entry.is_dir else Formatters.byte_count(entry.file_size)}"
        )

        if entry.is_dir:
            self._pwd_row.set_visible(False)
            self._member_scroll.set_visible(False)
            return

        if entry.file_size > _MAX_ZIP_MEMBER_BYTES:
            self._pwd_row.set_visible(False)
            self._member_scroll.set_visible(True)
            self._member_tv.get_buffer().set_text(
                f"成员大小 ({Formatters.byte_count(entry.file_size)}) 超出 1 MiB 安全预览上限，已跳过解压。"
            )
            return

        if entry.encrypted:
            if entry.is_aes:
                self._pwd_row.set_visible(False)
                self._member_scroll.set_visible(True)
                self._member_tv.get_buffer().set_text("此成员使用 AES 加密，当前只读归档视图仅支持传统 ZipCrypto 解密。")
                return
            if self._session_password is None:
                self._pwd_row.set_visible(True)
                self._member_scroll.set_visible(False)
                self._pwd_entry.grab_focus()
                return

        self._pwd_row.set_visible(False)
        self._read_member_async(entry, self._session_password)

    def _unlock_selected_member(self) -> None:
        if self._selected_entry is None:
            return
        raw_pwd = self._pwd_entry.get_text()
        if not raw_pwd:
            self._pwd_err_lbl.set_text("请输入解密密码")
            self._pwd_err_lbl.set_visible(True)
            return
        pwd_bytes = raw_pwd.encode("utf-8")
        self._pwd_err_lbl.set_visible(False)
        self._read_member_async(self._selected_entry, pwd_bytes)

    def _read_member_async(self, entry: _ZipEntryRow, pwd: Optional[bytes]) -> None:
        zip_path = self._zip_path
        if not zip_path:
            return
        gen = self._load_generation
        cancel = self._cancel_event
        self._member_scroll.set_visible(True)
        self._member_tv.get_buffer().set_text("正在读取成员内容…")

        def _worker() -> None:
            try:
                with zipfile.ZipFile(zip_path, "r") as zf:
                    with zf.open(entry.raw_name, "r", pwd=pwd) as member_fh:
                        data = member_fh.read(_MAX_ZIP_MEMBER_BYTES + 1)
                if cancel.is_set():
                    return
                if len(data) > _MAX_ZIP_MEMBER_BYTES:
                    data = data[:_MAX_ZIP_MEMBER_BYTES]
                if b"\x00" in data[:4096]:
                    text = f"二进制成员 ({Formatters.byte_count(entry.file_size)})，不支持纯文本内联展示。"
                    is_text = False
                else:
                    decoded = data.decode("utf-8", errors="replace")
                    truncated = len(decoded) > _MAX_ZIP_TEXT_CHARS
                    text = decoded[:_MAX_ZIP_TEXT_CHARS] + ("\n\n…（已按 12,000 字符安全上限截断）" if truncated else "")
                    is_text = True
                GLib.idle_add(self._finish_member_ok, entry, pwd, text, is_text, gen)
            except (RuntimeError, zipfile.BadZipFile, zlib.error):
                if not cancel.is_set():
                    GLib.idle_add(self._finish_member_pwd_error, entry, gen)
            except Exception as exc:
                if not cancel.is_set():
                    GLib.idle_add(self._finish_member_generic_error, str(exc), gen)

        threading.Thread(target=_worker, name="lumen-v15-zip-member", daemon=True).start()

    def _finish_member_ok(
        self,
        entry: _ZipEntryRow,
        pwd: Optional[bytes],
        text: str,
        is_text: bool,
        gen: int,
    ) -> bool:
        if not self.is_current_generation(gen) or self._selected_entry != entry:
            return False
        if entry.encrypted and pwd is not None:
            self._session_password = pwd
        self._pwd_row.set_visible(False)
        self._pwd_err_lbl.set_visible(False)
        self._member_scroll.set_visible(True)
        self._member_tv.get_buffer().set_text(text)
        self._active_member_text = text if is_text else None
        return False

    def _finish_member_pwd_error(self, entry: _ZipEntryRow, gen: int) -> bool:
        if not self.is_current_generation(gen) or self._selected_entry != entry:
            return False
        self._session_password = None
        self._pwd_row.set_visible(True)
        self._pwd_err_lbl.set_text("密码错误或校验失败，请重试。")
        self._pwd_err_lbl.set_visible(True)
        self._member_scroll.set_visible(False)
        self._pwd_entry.grab_focus()
        return False

    def _finish_member_generic_error(self, message: str, gen: int) -> bool:
        if not self.is_current_generation(gen):
            return False
        self._member_scroll.set_visible(True)
        self._member_tv.get_buffer().set_text(f"成员读取失败：{message}")
        return False

    def _open_external(self) -> None:
        if self._zip_path:
            open_file_external(
                self._zip_path,
                parent=self.current_context.parent_window if self.current_context else None,
            )

    def copy_primary_content(self) -> None:
        if self._active_member_text and self.current_context is not None:
            display = Gdk.Display.get_default()
            if display is not None:
                self.current_context.store.mark_self_clipboard_write()
                display.get_clipboard().set(self._active_member_text)
                self.current_context.on_toast("已复制成员文本")
                return
        super().copy_primary_content()

    def teardown(self) -> None:
        super().teardown()
        self._cancel_event.set()
        self._session_password = None
        self._active_member_text = None
        self._selected_entry = None
        self._entries.clear()
        self._clear_list()
        try:
            self._pwd_entry.set_text("")
            self._member_tv.get_buffer().set_text("")
        except Exception:
            pass
        self._temp_zip_path = None
        self._zip_path = None


class _V15ZipPreviewRenderer:
    renderer_id = "v15.gtk4.zip"
    priority = 85

    def can_render(self, item: PreviewItem) -> bool:
        return _is_zip_item(item)

    def create_view(self, item: PreviewItem, context: PreviewContext) -> PreviewRendererView:
        return _V15ZipPreviewView()


@dataclass(frozen=True)
class _FolderEntryRow:
    name: str
    full_path: str
    is_dir: bool
    byte_size: int


class _V15FolderPreviewView(PreviewRendererView):
    """Read-only, cancellable local folder listing renderer."""

    def __init__(self) -> None:
        super().__init__()
        self._cancel_event = threading.Event()
        self._folder_path: Optional[str] = None
        self._entry_glyphs: list[tuple[V15GlyphWidget, ContentIdentity]] = []
        self._is_dark = V15Motion.is_dark_theme()

        toolbar, self._info_label, right_box = make_renderer_toolbar()
        self._info_label.set_text("文件夹")
        right_box.append(make_pill_button("在文件管理器中打开", self._open_external))
        self.append(toolbar)

        self._scroll = Gtk.ScrolledWindow()
        self._scroll.set_policy(Gtk.PolicyType.NEVER, Gtk.PolicyType.AUTOMATIC)
        self._scroll.set_propagate_natural_width(False)
        self._scroll.set_propagate_natural_height(False)
        self._scroll.set_hexpand(True)
        self._scroll.set_vexpand(True)
        self._scroll.set_margin_top(6)

        self._list_box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=2)
        self._scroll.set_child(self._list_box)
        self.append(self._scroll)

    def apply_theme(self, palette: LumenPalette) -> None:
        self._is_dark = bool(palette.is_dark)
        for widget, ident in self._entry_glyphs:
            widget.set_identity(ident, self._is_dark)

    def _clear_list(self) -> None:
        self._entry_glyphs.clear()
        while True:
            child = self._list_box.get_first_child()
            if child is None:
                break
            self._list_box.remove(child)

    def _show_message(self, msg: str) -> None:
        self._clear_list()
        lbl = Gtk.Label(label=msg)
        lbl.add_css_class("v15-ql-entry-meta")
        lbl.set_wrap(True)
        lbl.set_halign(Gtk.Align.CENTER)
        lbl.set_valign(Gtk.Align.CENTER)
        lbl.set_vexpand(True)
        self._list_box.append(lbl)

    def load(self, item: PreviewItem, context: PreviewContext) -> None:
        self.teardown()
        super().load(item, context)
        self._cancel_event = threading.Event()
        gen = self.next_generation()
        self._is_dark = bool(context.palette.is_dark)
        path = _resolve_candidate_path(item)
        self._folder_path = path

        if not path or not os.path.isdir(path):
            self._info_label.set_text("文件夹不可用")
            self._show_message("此文件夹路径在本机不可访问或已被移除。")
            return

        self._info_label.set_text("正在扫描文件夹…")
        self._show_message("正在读取目录内容…")
        cancel = self._cancel_event

        def _worker() -> None:
            try:
                rows: list[_FolderEntryRow] = []
                dir_count = 0
                file_count = 0
                truncated = False
                with os.scandir(path) as it:
                    for entry in it:
                        if cancel.is_set():
                            return
                        try:
                            is_dir = entry.is_dir(follow_symlinks=False)
                            size = 0 if is_dir else entry.stat(follow_symlinks=False).st_size
                        except OSError:
                            is_dir = False
                            size = 0
                        if is_dir:
                            dir_count += 1
                        else:
                            file_count += 1
                        if len(rows) < _MAX_FOLDER_ENTRIES:
                            rows.append(
                                _FolderEntryRow(
                                    name=entry.name,
                                    full_path=entry.path,
                                    is_dir=is_dir,
                                    byte_size=max(0, int(size)),
                                )
                            )
                        else:
                            truncated = True
                if cancel.is_set():
                    return
                rows.sort(key=lambda r: (0 if r.is_dir else 1, r.name.lower()))
                GLib.idle_add(self._finish_scan_ok, rows, dir_count, file_count, truncated, gen)
            except Exception as exc:
                if not cancel.is_set():
                    GLib.idle_add(self._finish_scan_error, f"无法读取文件夹：{exc}", gen)

        threading.Thread(target=_worker, name="lumen-v15-folder", daemon=True).start()

    def _finish_scan_error(self, message: str, gen: int) -> bool:
        if not self.is_current_generation(gen):
            return False
        self._info_label.set_text("文件夹")
        self._show_message(message)
        return False

    def _finish_scan_ok(
        self,
        rows: list[_FolderEntryRow],
        dir_count: int,
        file_count: int,
        truncated: bool,
        gen: int,
    ) -> bool:
        if not self.is_current_generation(gen):
            return False
        parts: list[str] = ["文件夹"]
        if dir_count > 0:
            parts.append(f"{dir_count} 个子目录")
        if file_count > 0:
            parts.append(f"{file_count} 个文件")
        if dir_count == 0 and file_count == 0:
            parts.append("空目录")
        if truncated:
            parts.append(f"显示前 {len(rows)} 项")
        self._info_label.set_text(" · ".join(parts))

        self._clear_list()
        if not rows:
            self._show_message("此文件夹为空。")
            return False

        registry = V15ContentIdentityRegistry.shared()
        for entry in rows:
            row = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=8)
            row.add_css_class("v15-ql-entry-row")
            row.set_hexpand(True)

            ident = registry.identity_for_file_path(entry.full_path + ("/" if entry.is_dir else ""))
            icon = V15GlyphWidget(size=16.0, identity=ident, is_dark=self._is_dark)
            self._entry_glyphs.append((icon, ident))
            row.append(icon)

            name_lbl = Gtk.Label(label=entry.name + ("/" if entry.is_dir else ""))
            name_lbl.add_css_class("v15-ql-entry-name")
            name_lbl.set_xalign(0.0)
            name_lbl.set_hexpand(True)
            name_lbl.set_ellipsize(Pango.EllipsizeMode.END)
            row.append(name_lbl)

            meta_lbl = Gtk.Label(label="文件夹" if entry.is_dir else Formatters.byte_count(entry.byte_size))
            meta_lbl.add_css_class("v15-ql-entry-meta")
            row.append(meta_lbl)

            self._list_box.append(row)
        return False

    def _open_external(self) -> None:
        if self._folder_path:
            open_file_external(
                self._folder_path,
                parent=self.current_context.parent_window if self.current_context else None,
            )

    def teardown(self) -> None:
        super().teardown()
        self._cancel_event.set()
        self._folder_path = None
        self._clear_list()


class _V15FolderPreviewRenderer:
    renderer_id = "v15.gtk4.folder"
    priority = 85

    def can_render(self, item: PreviewItem) -> bool:
        return _is_folder_item(item)

    def create_view(self, item: PreviewItem, context: PreviewContext) -> PreviewRendererView:
        return _V15FolderPreviewView()


class _V15CsvPreviewView(PreviewRendererView):
    """Read-only, cancellable CSV/TSV tabular preview renderer (up to 250 rows × 40 cols)."""

    def __init__(self) -> None:
        super().__init__()
        self._cancel_event = threading.Event()
        self._raw_text: str = ""

        toolbar, self._info_label, right_box = make_renderer_toolbar()
        self._info_label.set_text("CSV 表格")
        right_box.append(make_pill_button("复制表格文本", self.copy_primary_content))
        self.append(toolbar)

        self._scroll = Gtk.ScrolledWindow()
        self._scroll.set_policy(Gtk.PolicyType.AUTOMATIC, Gtk.PolicyType.AUTOMATIC)
        self._scroll.set_propagate_natural_width(False)
        self._scroll.set_propagate_natural_height(False)
        self._scroll.set_hexpand(True)
        self._scroll.set_vexpand(True)
        self._scroll.set_margin_top(6)
        self.append(self._scroll)

    def _show_message(self, msg: str) -> None:
        lbl = Gtk.Label(label=msg)
        lbl.add_css_class("v15-ql-entry-meta")
        lbl.set_wrap(True)
        lbl.set_halign(Gtk.Align.CENTER)
        lbl.set_valign(Gtk.Align.CENTER)
        self._scroll.set_child(lbl)

    def load(self, item: PreviewItem, context: PreviewContext) -> None:
        self.teardown()
        super().load(item, context)
        self._cancel_event = threading.Event()
        gen = self.next_generation()
        self._info_label.set_text("正在解析表格…")
        self._show_message("正在读取 CSV/TSV 内容…")

        delim = "\t" if (_resolve_candidate_path(item) or "").lower().endswith(".tsv") else ","

        if item.local_path and os.path.isfile(item.local_path):
            path = item.local_path
            cancel = self._cancel_event

            def _worker() -> None:
                try:
                    with open(path, "rb") as fh:
                        raw = fh.read(_MAX_CSV_BYTES).decode("utf-8", errors="replace")
                    if cancel.is_set():
                        return
                    rows = self._parse_rows(raw, delim)
                    GLib.idle_add(self._finish_rows, raw, rows, gen)
                except Exception as exc:
                    if not cancel.is_set():
                        GLib.idle_add(self._finish_error, f"无法读取表格：{exc}", gen)

            threading.Thread(target=_worker, name="lumen-v15-csv", daemon=True).start()
            return

        if item.clipboard_item is not None and item.clipboard_item.kind == "file":
            def _ok(res: tuple[bytes, str]) -> None:
                if not self.is_current_generation(gen):
                    return
                raw = res[0][:_MAX_CSV_BYTES].decode("utf-8", errors="replace")
                rows = self._parse_rows(raw, delim)
                self._finish_rows(raw, rows, gen)

            def _err(exc: Exception) -> None:
                if not self.is_current_generation(gen):
                    return
                self._finish_error(f"无法获取表格：{exc}", gen)

            context.store.api.fetch_item_file_data(
                item.clipboard_item.id,
                index=item.file_index or 0,
                on_success=_ok,
                on_error=_err,
            )
            return

        self._finish_error("表格内容不可用。", gen)

    @staticmethod
    def _parse_rows(raw: str, delim: str) -> list[list[str]]:
        reader = csv.reader(io.StringIO(raw), delimiter=delim)
        rows: list[list[str]] = []
        for row in reader:
            rows.append([str(c) for c in row[:_MAX_CSV_COLS]])
            if len(rows) >= _MAX_CSV_ROWS:
                break
        return rows

    def _finish_error(self, msg: str, gen: int) -> bool:
        if not self.is_current_generation(gen):
            return False
        self._info_label.set_text("CSV 表格")
        self._show_message(msg)
        return False

    def _finish_rows(self, raw: str, rows: list[list[str]], gen: int) -> bool:
        if not self.is_current_generation(gen):
            return False
        self._raw_text = raw
        if not rows:
            self._info_label.set_text("CSV 表格 · 空文件")
            self._show_message("表格为空。")
            return False

        col_count = max(1, max(len(r) for r in rows))
        self._info_label.set_text(f"CSV 表格 · {len(rows)} 行 × {col_count} 列")

        grid = Gtk.Grid()
        grid.set_row_spacing(0)
        grid.set_column_spacing(0)

        for r_idx, row in enumerate(rows):
            is_hdr = r_idx == 0
            rn = Gtk.Label(label="#" if is_hdr else str(r_idx))
            rn.add_css_class("v15-ql-csv-hdr" if is_hdr else "v15-ql-csv-cell")
            rn.set_xalign(0.5)
            grid.attach(rn, 0, r_idx, 1, 1)

            for c_idx in range(col_count):
                val = row[c_idx] if c_idx < len(row) else ""
                cell = Gtk.Label(label=val)
                cell.add_css_class("v15-ql-csv-hdr" if is_hdr else "v15-ql-csv-cell")
                cell.set_xalign(0.0)
                cell.set_selectable(True)
                cell.set_ellipsize(Pango.EllipsizeMode.END)
                cell.set_max_width_chars(32)
                grid.attach(cell, c_idx + 1, r_idx, 1, 1)

        self._scroll.set_child(grid)
        return False

    def copy_primary_content(self) -> None:
        if self._raw_text and self.current_context is not None:
            display = Gdk.Display.get_default()
            if display is not None:
                self.current_context.store.mark_self_clipboard_write()
                display.get_clipboard().set(self._raw_text)
                self.current_context.on_toast("已复制表格内容")
                return
        super().copy_primary_content()

    def teardown(self) -> None:
        super().teardown()
        self._cancel_event.set()
        self._raw_text = ""
        self._scroll.set_child(None)


class _V15CsvPreviewRenderer:
    renderer_id = "v15.gtk4.csv"
    priority = 85

    def can_render(self, item: PreviewItem) -> bool:
        return _is_csv_item(item)

    def create_view(self, item: PreviewItem, context: PreviewContext) -> PreviewRendererView:
        return _V15CsvPreviewView()


def _ensure_v15_extra_renderers_registered() -> None:
    global _V15_EXTRA_RENDERERS_REGISTERED
    if _V15_EXTRA_RENDERERS_REGISTERED:
        return
    registry = PreviewRegistry.shared()
    registry.register(_V15FolderPreviewRenderer())
    registry.register(_V15ZipPreviewRenderer())
    registry.register(_V15CsvPreviewRenderer())
    _V15_EXTRA_RENDERERS_REGISTERED = True


# ---------------------------------------------------------------------------
# Fixed-640px-Content Modal Host Container
# ---------------------------------------------------------------------------


class _V15QLModalHost(Gtk.Widget):
    """Decouples top-level Quick Look window size from embedded renderer natural sizes.

    - Reports horizontal `(min(MIN_WIDTH, target_w), target_w)` and vertical
      `(MIN_HEIGHT, target_h)` so wide preview paintables (e.g. 110-DPI `pdftoppm`
      PDF pages or long labels) never stretch the GTK4 Wayland `xdg_toplevel` past
      `min(640, 90% monitor width)`.
    - Keeps the content card fixed at `min(allocated_width, target_width)` (`640px`
      max, centered horizontally when wider) while staying resizable in height and
      down to `MIN_WIDTH`.
    """

    def __init__(self, child: Gtk.Widget, *, target_width: int, target_height: int) -> None:
        super().__init__()
        self.set_hexpand(True)
        self.set_vexpand(True)
        self.set_overflow(Gtk.Overflow.HIDDEN)
        self._child: Optional[Gtk.Widget] = child
        self._target_width: int = max(1, int(target_width))
        self._target_height: int = max(V15QuickLookTokens.MIN_HEIGHT, int(target_height))
        child.set_parent(self)

    def set_target_size(self, width: int, height: int) -> None:
        nw = max(1, int(width))
        nh = max(V15QuickLookTokens.MIN_HEIGHT, int(height))
        if nw != self._target_width or nh != self._target_height:
            self._target_width = nw
            self._target_height = nh
            self.queue_resize()

    def do_dispose(self) -> None:
        if self._child is not None:
            self._child.unparent()
            self._child = None
        Gtk.Widget.do_dispose(self)

    def do_measure(self, orientation: Gtk.Orientation, for_size: int) -> tuple[int, int, int, int]:
        if orientation == Gtk.Orientation.HORIZONTAL:
            nat_w = max(1, self._target_width)
            min_w = min(nat_w, V15QuickLookTokens.MIN_WIDTH)
            return (min_w, nat_w, -1, -1)
        nat_h = max(V15QuickLookTokens.MIN_HEIGHT, self._target_height)
        min_h = min(nat_h, V15QuickLookTokens.MIN_HEIGHT)
        return (min_h, nat_h, -1, -1)

    def do_size_allocate(self, width: int, height: int, baseline: int) -> None:
        if self._child is None or not self._child.should_layout() or width <= 0 or height <= 0:
            return
        card_w = min(width, self._target_width)
        ox = max(0, (width - card_w) // 2)
        self._child.measure(Gtk.Orientation.HORIZONTAL, height)
        self._child.measure(Gtk.Orientation.VERTICAL, card_w)
        transform = Gsk.Transform.new().translate(Graphene.Point().init(float(ox), 0.0)) if ox > 0 else None
        self._child.allocate(card_w, height, baseline, transform)


# ---------------------------------------------------------------------------
# Main V15 Quick Look Peek Modal Window
# ---------------------------------------------------------------------------


class V15QuickLookWindow(Gtk.Window):
    """Strict Paste Lumen V15 floating 640px Quick Look Peek Modal."""

    _shared_instance: Optional["V15QuickLookWindow"] = None

    def __init__(self, application: Optional[Gtk.Application] = None) -> None:
        super().__init__(application=application, title="Lumen Quick Look")
        CssThemeManager.ensure_installed()
        V15QuickLookCssProvider.ensure_installed()
        _ensure_v15_extra_renderers_registered()

        # Keep GTK4 CSD active for native system window shadow, 19px rounded corners,
        # and invisible edge resize handles, while hiding the system titlebar completely.
        self.set_decorated(True)
        self.set_resizable(True)
        self.set_hide_on_close(True)
        empty_titlebar = Gtk.Box()
        empty_titlebar.set_visible(False)
        self.set_titlebar(empty_titlebar)

        self.add_css_class("v15-ql-window")
        self.set_overflow(Gtk.Overflow.HIDDEN)
        self.set_size_request(V15QuickLookTokens.MIN_WIDTH, V15QuickLookTokens.MIN_HEIGHT)
        self.set_default_size(
            V15QuickLookTokens.DEFAULT_WIDTH,
            V15QuickLookTokens.DEFAULT_HEIGHT,
        )

        self._store = ClipboardStore.shared()
        self._registry = PreviewRegistry.shared()
        # Isolated per-session cache released on close & item switch without evicting
        # Orbit or Library thumbnail caches.
        self._session_cache = BoundedPreviewCache()
        self._x11 = X11Helper()

        self._queue: list[PreviewItem] = []
        self._active_index: int = 0
        self._active_view: Optional[PreviewRendererView] = None
        self._active_stage_child: Optional[Gtk.Widget] = None
        self._source: V15QuickLookSource = V15QuickLookSource.LIBRARY

        self._render_epoch: int = 0
        self._transition_token: int = 0
        self._is_closing: bool = False
        self._has_user_resized: bool = False
        self._in_programmatic_resize: bool = False
        self._unmaximize_guard_until_us: int = 0
        self._last_programmatic_size: tuple[int, int] = (
            V15QuickLookTokens.DEFAULT_WIDTH,
            V15QuickLookTokens.DEFAULT_HEIGHT,
        )
        self._active_error_message: Optional[str] = None

        # Focus restoration state
        self._owner_window: Optional[Gtk.Window] = None
        self._saved_x11_focus_xid: Optional[int] = None
        self._on_dismiss_restore_focus: Optional[Callable[[], None]] = None
        self._on_orbit_paste_succeeded: Optional[Callable[[str], None]] = None
        self.on_toast: Optional[Callable[[str], None]] = None

        # Transient timers & frame-clock animators
        self._primary_reset_timer_id: int = 0
        self._error_reset_timer_id: int = 0
        self._orbit_dismiss_timer_id: int = 0
        self._enter_watchdog_id: int = 0
        self._exit_watchdog_id: int = 0
        self._card_anim_tick_id: int = 0
        self._card_anim_from: float = 1.0
        self._card_anim_to: float = 1.0
        self._card_anim_start_us: int = 0
        self._card_anim_dur_us: int = 0
        self._card_anim_done: Optional[Callable[[], None]] = None

        self._stage_anim_tick_id: int = 0
        self._stage_anim_from: float = 1.0
        self._stage_anim_to: float = 1.0
        self._stage_anim_start_us: int = 0
        self._stage_anim_dur_us: int = 0

        self._build_ui()
        self._install_controllers()
        self._apply_theme(V15Motion.is_dark_theme())

        self._obs_id = self._store.add_observer(self._on_store_event)
        self.connect("close-request", self._on_close_request)
        self.connect("notify::maximized", self._on_maximized_notify)
        self.connect("notify::default-width", self._on_size_property_notify)
        self.connect("notify::default-height", self._on_size_property_notify)

    @classmethod
    def shared(cls, application: Optional[Gtk.Application] = None) -> "V15QuickLookWindow":
        if cls._shared_instance is None:
            cls._shared_instance = cls(application=application)
        elif application is not None and cls._shared_instance.get_application() is None:
            cls._shared_instance.set_application(application)
        return cls._shared_instance

    @classmethod
    def peek_shared(cls) -> Optional["V15QuickLookWindow"]:
        """Returns existing shared instance without instantiating a new window."""
        return cls._shared_instance

    @property
    def current_source(self) -> V15QuickLookSource:
        return self._source

    @property
    def is_preview_visible(self) -> bool:
        return bool(self.get_visible()) and not self._is_closing

    # ------------------------------------------------------------------
    # UI Hierarchy (Strict Prototype Peek Modal Shell)
    # ------------------------------------------------------------------

    def _build_ui(self) -> None:
        pad = V15QuickLookTokens.CARD_PADDING
        card = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=0)
        card.add_css_class("v15-ql-card")
        card.set_hexpand(True)
        card.set_vexpand(True)
        self._card_box = card

        # Top 23px WindowHandle drag rim ensures borderless GNOME CSD modal is draggable
        # both from the top rim AND from the title/status areas without hijacking buttons.
        top_drag_rim = Gtk.WindowHandle()
        top_drag_rim.set_size_request(-1, pad)
        top_drag_rim.set_hexpand(True)
        card.append(top_drag_rim)

        inner = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=0)
        inner.set_hexpand(True)
        inner.set_vexpand(True)
        inner.set_margin_start(pad)
        inner.set_margin_end(pad)
        card.append(inner)

        # 1. Header row: h2 (20px / -0.04em / margin 0 0 15) + multi-item `‹ n / m ›`
        title_row = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=10)
        title_row.set_size_request(-1, V15QuickLookTokens.TITLE_ROW_HEIGHT)
        title_row.set_margin_bottom(V15QuickLookTokens.TITLE_BOTTOM_MARGIN)
        title_row.set_valign(Gtk.Align.CENTER)

        self._title_label = Gtk.Label(label="内容预览")
        self._title_label.add_css_class("v15-ql-title")
        self._title_label.set_xalign(0.0)
        self._title_label.set_hexpand(True)
        self._title_label.set_ellipsize(Pango.EllipsizeMode.END)
        self._title_label.set_single_line_mode(True)
        self._title_label.set_width_chars(1)
        self._title_label.set_max_width_chars(48)
        title_attrs = Pango.AttrList()
        title_attrs.insert(
            Pango.attr_letter_spacing_new(int(round(V15QuickLookTokens.TITLE_LETTER_SPACING_PX * Pango.SCALE)))
        )
        self._title_label.set_attributes(title_attrs)

        # Native GTK4 WindowHandle lets users drag Quick Look by its title on Wayland & X11
        title_drag = Gtk.WindowHandle()
        title_drag.set_hexpand(True)
        title_drag.set_child(self._title_label)
        title_row.append(title_drag)

        # Right-aligned multi-item pager: `‹ n / m ›` (32×32 hit, hidden when single item)
        pager = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=V15QuickLookTokens.NAV_GAP)
        pager.set_valign(Gtk.Align.CENTER)
        pager.set_visible(False)

        self._prev_btn = _V15QLNavIconButton(
            "left",
            tooltip="上一项 (←)",
            accessible_name="上一项",
            on_click=lambda: self.step_queue(-1),
        )
        self._counter_label = Gtk.Label(label="")
        self._counter_label.add_css_class("v15-ql-counter")
        self._counter_label.set_size_request(38, -1)
        self._counter_label.set_xalign(0.5)

        self._next_btn = _V15QLNavIconButton(
            "right",
            tooltip="下一项 (→)",
            accessible_name="下一项",
            on_click=lambda: self.step_queue(1),
        )
        pager.append(self._prev_btn)
        pager.append(self._counter_label)
        pager.append(self._next_btn)
        self._pager_box = pager
        title_row.append(pager)

        inner.append(title_row)

        # 2. Content well (`.detail-preview`: bg var(--base), radius 12, padding 14, min-height 135)
        well = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=0)
        well.add_css_class("v15-ql-well")
        well.set_overflow(Gtk.Overflow.HIDDEN)
        well.set_hexpand(True)
        well.set_vexpand(True)
        well.set_size_request(-1, V15QuickLookTokens.CONTENT_MIN_HEIGHT)
        self._content_well = well

        well_pad = V15QuickLookTokens.CONTENT_PADDING
        stage = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=0)
        stage.set_hexpand(True)
        stage.set_vexpand(True)
        stage.set_margin_top(well_pad)
        stage.set_margin_bottom(well_pad)
        stage.set_margin_start(well_pad)
        stage.set_margin_end(well_pad)
        self._stage_container = stage
        well.append(stage)
        inner.append(well)

        # 3. Bottom 43px status bar + 关闭 (secondary) + 复制/粘贴 (primary #5279df)
        footer = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=12)
        footer.set_size_request(-1, V15QuickLookTokens.FOOTER_HEIGHT)
        footer.set_margin_top(V15QuickLookTokens.FOOTER_TOP_MARGIN)
        footer.set_valign(Gtk.Align.CENTER)

        self._status_label = Gtk.Label(label="")
        self._status_label.add_css_class("v15-ql-status")
        self._status_label.set_xalign(0.0)
        self._status_label.set_hexpand(True)
        self._status_label.set_ellipsize(Pango.EllipsizeMode.END)
        self._status_label.set_single_line_mode(True)
        self._status_label.set_width_chars(1)
        self._status_label.set_max_width_chars(48)

        status_drag = Gtk.WindowHandle()
        status_drag.set_hexpand(True)
        status_drag.set_child(self._status_label)
        footer.append(status_drag)

        actions = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=V15QuickLookTokens.FOOTER_ACTIONS_GAP)
        actions.set_valign(Gtk.Align.CENTER)

        self._close_btn = _V15QLSecondaryButton(
            "关闭",
            tooltip="关闭预览 (Esc)",
            accessible_name="关闭预览",
            on_click=lambda: self.close_animated(restore_source_focus=True),
        )
        self._primary_btn = _V15QLPrimaryButton(
            "复制",
            glyph="copy",
            tooltip="复制到剪贴板 (Enter)",
            on_click=self._perform_primary_action,
        )
        actions.append(self._close_btn)
        actions.append(self._primary_btn)
        footer.append(actions)

        inner.append(footer)

        bottom_drag_rim = Gtk.WindowHandle()
        bottom_drag_rim.set_size_request(-1, pad)
        bottom_drag_rim.set_hexpand(True)
        card.append(bottom_drag_rim)

        self._modal_host = _V15QLModalHost(
            card,
            target_width=V15QuickLookTokens.DEFAULT_WIDTH,
            target_height=V15QuickLookTokens.DEFAULT_HEIGHT,
        )
        self.set_child(self._modal_host)

    def _install_controllers(self) -> None:
        key_ctrl = Gtk.EventControllerKey.new()
        key_ctrl.set_propagation_phase(Gtk.PropagationPhase.CAPTURE)
        key_ctrl.connect("key-pressed", self._on_key_pressed)
        self.add_controller(key_ctrl)

        drop_target = Gtk.DropTarget.new(Gdk.FileList, Gdk.DragAction.COPY)
        drop_target.connect("drop", self._on_files_dropped)
        self.add_controller(drop_target)

    # ------------------------------------------------------------------
    # Public Presentation & Lifecycle Entry Points
    # ------------------------------------------------------------------

    def open_clipboard_items(
        self,
        items: list[ClipboardItem],
        initial_id: Optional[str] = None,
        *,
        source: V15QuickLookSource = V15QuickLookSource.LIBRARY,
        owner_window: Optional[Gtk.Window] = None,
        on_toast: Optional[Callable[[str], None]] = None,
        on_orbit_paste_succeeded: Optional[Callable[[str], None]] = None,
        on_dismiss_restore_focus: Optional[Callable[[], None]] = None,
    ) -> None:
        flattened = self._build_clipboard_preview_queue(items)
        if not flattened:
            return
        start_idx = 0
        if initial_id:
            for idx, entry in enumerate(flattened):
                if entry.id == initial_id or (entry.clipboard_item and entry.clipboard_item.id == initial_id):
                    start_idx = idx
                    break

        self._capture_focus_origin_if_opening(owner_window)
        self._source = source
        self.on_toast = on_toast
        self._on_orbit_paste_succeeded = on_orbit_paste_succeeded
        self._on_dismiss_restore_focus = on_dismiss_restore_focus
        self._present_queue(flattened, start_idx)

    def present_local_files(
        self,
        paths: list[str],
        *,
        owner_window: Optional[Gtk.Window] = None,
        on_toast: Optional[Callable[[str], None]] = None,
        on_dismiss_restore_focus: Optional[Callable[[], None]] = None,
    ) -> None:
        items = self._build_local_preview_items(paths)
        if not items:
            return
        self._capture_focus_origin_if_opening(owner_window)
        self._source = V15QuickLookSource.LOCAL
        if on_toast is not None:
            self.on_toast = on_toast
        self._on_orbit_paste_succeeded = None
        if on_dismiss_restore_focus is not None:
            self._on_dismiss_restore_focus = on_dismiss_restore_focus
        self._present_queue(items, 0)

    def close_animated(self, restore_source_focus: bool = True) -> None:
        self._cancel_transient_timers()
        # Immediately stop playback, cancel pending async parsing, clear secrets & release cache.
        self._teardown_active_renderer(clear_session_cache=True)

        restore_cb = self._on_dismiss_restore_focus if restore_source_focus else None
        owner_win = self._owner_window if restore_source_focus else None
        x11_xid = self._saved_x11_focus_xid if restore_source_focus else None
        self._on_dismiss_restore_focus = None
        self._on_orbit_paste_succeeded = None
        self._owner_window = None
        self._saved_x11_focus_xid = None

        if not self.get_visible():
            self._is_closing = False
            self._restore_focus(restore_cb, owner_win, x11_xid)
            return

        self._transition_token += 1
        token = self._transition_token
        self._is_closing = True

        def _finish_close() -> None:
            if self._transition_token != token:
                return
            if self._exit_watchdog_id:
                try:
                    GLib.source_remove(self._exit_watchdog_id)
                except Exception:
                    pass
                self._exit_watchdog_id = 0
            self._is_closing = False
            self.set_visible(False)
            self._card_box.set_opacity(1.0)
            self._restore_focus(restore_cb, owner_win, x11_xid)

        if not V15Motion.is_enabled() or not self.get_mapped():
            self._stop_card_animation()
            _finish_close()
            return

        self._animate_card_opacity(
            float(self._card_box.get_opacity()),
            0.0,
            V15QuickLookTokens.EXIT_DURATION_S,
            on_done=_finish_close,
        )
        # Safety watchdog guarantees Esc / 关闭 button never stall if Wayland pauses frame ticks.
        exit_watchdog_ms = int(round(V15QuickLookTokens.EXIT_DURATION_S * 1000)) + 100

        def _on_exit_watchdog() -> bool:
            self._exit_watchdog_id = 0
            if self._transition_token == token and self._is_closing:
                self._stop_card_animation()
                _finish_close()
            return False

        self._exit_watchdog_id = GLib.timeout_add(exit_watchdog_ms, _on_exit_watchdog)

    def shutdown(self) -> None:
        self._cancel_transient_timers()
        self._stop_card_animation()
        self._stop_stage_animation()
        self._teardown_active_renderer(clear_session_cache=True)
        if self._obs_id:
            self._store.remove_observer(self._obs_id)
            self._obs_id = ""
        self._on_dismiss_restore_focus = None
        self._on_orbit_paste_succeeded = None
        self._owner_window = None
        self._saved_x11_focus_xid = None
        if V15QuickLookWindow._shared_instance is self:
            V15QuickLookWindow._shared_instance = None

    # ------------------------------------------------------------------
    # Queue Builders (Supports Single/Batch Files, Directories, ZIP, CSV)
    # ------------------------------------------------------------------

    @staticmethod
    def _build_clipboard_preview_queue(items: list[ClipboardItem]) -> list[PreviewItem]:
        result: list[PreviewItem] = []
        for idx, clip in enumerate(items):
            if clip.kind == "file" and len(clip.files) == 1 and clip.primary_file_path:
                clean = clip.primary_file_path.strip()
                if os.path.isdir(clean):
                    name = os.path.basename(clean.rstrip("/")) or clean
                    result.append(
                        PreviewItem(
                            id=clip.id,
                            title=name,
                            subtitle=f"{clip.source_label} · {clip.relative_time}",
                            kind=PreviewKind("file", "folder"),
                            clipboard_item=clip,
                            file_index=0,
                            local_path=clean,
                            byte_size=clip.byte_size,
                            inline_text=None,
                            seed_index=idx,
                            collection_children=[],
                        )
                    )
                    continue
            wrapped = PreviewItem.from_clipboard_item(clip, seed_index=idx)
            if wrapped.kind.category == "text":
                ident = V15ContentIdentityRegistry.shared().identity(clip)
                if ident.family == ContentFamily.CODE:
                    wrapped.kind = PreviewKind("code", ident.language or "unknown")
            if wrapped.collection_children:
                for child in wrapped.collection_children:
                    # Preserve directory paths inside multi-file clipboard items too
                    if child.local_path is None and clip.files and child.file_index is not None:
                        if 0 <= child.file_index < len(clip.files):
                            cand = clip.files[child.file_index].strip()
                            if os.path.isdir(cand):
                                child.local_path = cand
                                child.kind = PreviewKind("file", "folder")
                    result.append(child)
            else:
                result.append(wrapped)
        return result

    @staticmethod
    def _build_local_preview_items(paths: list[str]) -> list[PreviewItem]:
        result: list[PreviewItem] = []
        for idx, raw in enumerate(paths):
            cleaned_raw = (raw or "").strip()
            if not cleaned_raw:
                continue
            clean = os.path.abspath(os.path.expanduser(cleaned_raw))
            if os.path.isdir(clean):
                name = os.path.basename(clean.rstrip("/")) or clean
                result.append(
                    PreviewItem(
                        id=f"local-dir:{clean}",
                        title=name,
                        subtitle="本地文件夹",
                        kind=PreviewKind("file", "folder"),
                        clipboard_item=None,
                        file_index=None,
                        local_path=clean,
                        byte_size=0,
                        inline_text=None,
                        seed_index=idx,
                        collection_children=[],
                    )
                )
                continue
            if not os.path.isfile(clean):
                continue
            try:
                size = os.path.getsize(clean)
            except OSError:
                size = 0
            result.append(
                PreviewItem(
                    id=f"local:{clean}",
                    title=os.path.basename(clean) or clean,
                    subtitle="本地文件",
                    kind=PreviewItem.classify_file_path(clean),
                    clipboard_item=None,
                    file_index=None,
                    local_path=clean,
                    byte_size=size,
                    inline_text=None,
                    seed_index=idx,
                    collection_children=[],
                )
            )
        return result

    # ------------------------------------------------------------------
    # Presentation, Dynamic 640px Sizing & Focus Restoration
    # ------------------------------------------------------------------

    def _capture_focus_origin_if_opening(self, owner_window: Optional[Gtk.Window]) -> None:
        if not self.get_visible() or self._is_closing:
            self._owner_window = owner_window
            self._saved_x11_focus_xid = None
            if owner_window is None and PlatformOrbitWindowHelper.is_x11_display():
                active = self._x11.get_active_window()
                own_xid = PlatformOrbitWindowHelper.window_xid(self)
                if active and active != own_xid:
                    self._saved_x11_focus_xid = active
        elif owner_window is not None:
            self._owner_window = owner_window

    def _restore_focus(
        self,
        restore_cb: Optional[Callable[[], None]],
        owner_win: Optional[Gtk.Window],
        x11_xid: Optional[int],
    ) -> None:
        if restore_cb is not None:
            try:
                restore_cb()
                return
            except Exception:
                pass
        if owner_win is not None and owner_win.get_visible():
            try:
                owner_win.present()
                return
            except Exception:
                pass
        if x11_xid and PlatformOrbitWindowHelper.is_x11_display():
            self._x11.restore_active_window(x11_xid)

    def _present_queue(self, next_queue: list[PreviewItem], start_index: int) -> None:
        self._cancel_transient_timers()
        self._active_error_message = None
        self._has_user_resized = False
        self._teardown_active_renderer(clear_session_cache=True)

        self._queue = next_queue
        self._active_index = max(0, min(len(next_queue) - 1, start_index))

        # Bind transient_for ONLY when invoked from Library so Orbit layer-shell viewports
        # or standalone `--preview` runs never anchor awkwardly to a hidden/edge window.
        if self._source == V15QuickLookSource.LIBRARY and self._owner_window is not None:
            self.set_transient_for(self._owner_window)
        else:
            self.set_transient_for(None)

        self._reset_primary_to_idle()
        self._apply_theme(V15Motion.is_dark_theme())

        was_visible = self.is_preview_visible
        self._is_closing = False

        initial_item = self._queue[self._active_index]
        self._apply_target_size(initial_item)
        # Never auto-play media when first opening Quick Look (§7.2 / Q06 / Q08 / A13)
        self._mount_active_renderer(animated=False, auto_play=False)
        self._show_animated(was_already_visible=was_visible)

    def _show_animated(self, *, was_already_visible: bool) -> None:
        self._transition_token += 1
        token = self._transition_token
        self._is_closing = False

        motion_on = V15Motion.is_enabled() and not was_already_visible
        if motion_on:
            self._card_box.set_opacity(0.0)
        else:
            self._stop_card_animation()
            self._card_box.set_opacity(1.0)

        # Prevent GNOME Mutter auto-maximize from expanding the 640×560 modal.
        self._unmaximize_guard_until_us = GLib.get_monotonic_time() + 500_000
        if self.is_maximized():
            self.unmaximize()
        self._enforce_programmatic_default_size()

        self.present()
        # Reset widget focus to window root so Esc / ← / → / Space route cleanly until tabbed
        self.set_focus(None)
        GLib.idle_add(self._ensure_not_maximized, priority=GLib.PRIORITY_DEFAULT)

        # Best-effort X11 keep-above when invoked from Orbit so peek floats over the rail
        if PlatformOrbitWindowHelper.is_x11_display():
            GLib.idle_add(self._apply_x11_float_hints, priority=GLib.PRIORITY_DEFAULT)

        if not motion_on:
            return

        def _done() -> None:
            if self._transition_token == token:
                self._card_box.set_opacity(1.0)

        self._animate_card_opacity(0.0, 1.0, V15QuickLookTokens.ENTER_DURATION_S, on_done=_done)
        # Safety watchdog ensures card never stays invisible if compositor pauses frame ticks
        watchdog_ms = int(round(V15QuickLookTokens.ENTER_DURATION_S * 1000)) + 120
        self._enter_watchdog_id = GLib.timeout_add(watchdog_ms, self._on_enter_watchdog, token)

    def _on_enter_watchdog(self, token: int) -> bool:
        self._enter_watchdog_id = 0
        if self._transition_token == token and self.get_visible() and not self._is_closing:
            self._stop_card_animation()
            self._card_box.set_opacity(1.0)
        return False

    def _apply_x11_float_hints(self) -> bool:
        if not self.get_visible() or self._is_closing:
            return False
        xid = PlatformOrbitWindowHelper.window_xid(self)
        if not xid:
            return False
        if not self._x11._ready or self._x11._lib is None:
            return False
        keep_above = self._source == V15QuickLookSource.ORBIT
        dpy = self._x11._open_display()
        if not dpy:
            return False
        try:
            root = self._x11._lib.XDefaultRootWindow(dpy)
            wm_state = self._x11._lib.XInternAtom(dpy, b"_NET_WM_STATE", 0)
            above_atom = self._x11._lib.XInternAtom(dpy, b"_NET_WM_STATE_ABOVE", 0)
            if wm_state and above_atom:
                ev = _XEvent()
                ev.xclient.type = self._x11._CLIENT_MESSAGE
                ev.xclient.window = xid
                ev.xclient.message_type = wm_state
                ev.xclient.format = 32
                ev.xclient.data.l[0] = 1 if keep_above else 0  # _NET_WM_STATE_ADD / REMOVE
                ev.xclient.data.l[1] = above_atom
                ev.xclient.data.l[2] = 0
                ev.xclient.data.l[3] = 2
                self._x11._lib.XSendEvent(
                    dpy,
                    root,
                    0,
                    self._x11._SUBSTRUCTURE_REDIRECT_MASK | self._x11._SUBSTRUCTURE_NOTIFY_MASK,
                    ctypes.byref(ev),
                )
            # Center on X11 workarea when shown from Orbit or standalone --preview
            if self._source in (V15QuickLookSource.ORBIT, V15QuickLookSource.LOCAL):
                work = self._x11.get_workarea()
                if work is not None:
                    wx, wy, ww, wh = work
                    tw, th = self._last_programmatic_size
                    cx = wx + max(0, (ww - tw) // 2)
                    cy = wy + max(0, (wh - th) // 2)
                    self._x11._lib.XMoveResizeWindow(dpy, xid, int(cx), int(cy), int(tw), int(th))
            if keep_above:
                self._x11._lib.XRaiseWindow(dpy, xid)
            self._x11._lib.XFlush(dpy)
        except Exception:
            pass
        finally:
            try:
                self._x11._lib.XCloseDisplay(dpy)
            except Exception:
                pass
        return False

    def _preferred_content_height(self, item: PreviewItem) -> int:
        if _is_folder_item(item) or _is_zip_item(item) or _is_csv_item(item):
            return V15QuickLookTokens.CONTENT_RICH_HEIGHT
        if item.kind.category in ("audio", "video", "pdf", "office", "image", "color", "collection", "code"):
            return V15QuickLookTokens.CONTENT_RICH_HEIGHT
        body = (item.inline_text or (item.clipboard_item.text if item.clipboard_item else "") or "")
        if len(body) > 260 or body.count("\n") >= 6:
            return V15QuickLookTokens.CONTENT_RICH_HEIGHT
        return V15QuickLookTokens.CONTENT_COMPACT_HEIGHT

    def _active_monitor_bounds(self) -> tuple[int, int]:
        display = self.get_display() or Gdk.Display.get_default()
        if display is not None:
            surface = self.get_surface()
            mon = display.get_monitor_at_surface(surface) if surface is not None else None
            if mon is None:
                monitors = display.get_monitors()
                if monitors.get_n_items() > 0:
                    mon = monitors.get_item(0)
            if mon is not None:
                g = mon.get_geometry()
                if g.width > 0 and g.height > 0:
                    return int(g.width), int(g.height)
        return (1440, 900)

    def _compute_target_size(self, item: PreviewItem) -> tuple[int, int]:
        mon_w, mon_h = self._active_monitor_bounds()
        cap_w = max(320, int(mon_w * V15QuickLookTokens.MAX_SCREEN_WIDTH_RATIO))
        target_w = min(V15QuickLookTokens.DEFAULT_WIDTH, cap_w)

        desired_h = V15QuickLookTokens.CHROME_VERTICAL_OVERHEAD + self._preferred_content_height(item)
        max_h = max(V15QuickLookTokens.MIN_HEIGHT, int(mon_h * V15QuickLookTokens.MAX_SCREEN_HEIGHT_RATIO))
        target_h = max(V15QuickLookTokens.MIN_HEIGHT, min(max_h, desired_h))
        return (target_w, target_h)

    def _enforce_programmatic_default_size(self) -> None:
        w, h = self._last_programmatic_size
        self._in_programmatic_resize = True
        try:
            self.set_default_size(w, h)
        finally:
            self._in_programmatic_resize = False

    def _apply_target_size(self, item: PreviewItem) -> None:
        if self._has_user_resized:
            return
        w, h = self._compute_target_size(item)
        self._last_programmatic_size = (w, h)
        self.set_size_request(min(V15QuickLookTokens.MIN_WIDTH, w), V15QuickLookTokens.MIN_HEIGHT)
        self._modal_host.set_target_size(w, h)
        self._in_programmatic_resize = True
        try:
            if self.is_maximized():
                self.unmaximize()
            self.set_default_size(w, h)
        finally:
            self._in_programmatic_resize = False

    def _on_maximized_notify(self, *_args: object) -> None:
        if not self.is_maximized() or self._is_closing:
            return
        if GLib.get_monotonic_time() <= self._unmaximize_guard_until_us:
            self.unmaximize()
            self._enforce_programmatic_default_size()

    def _ensure_not_maximized(self) -> bool:
        if not self.get_visible() or self._is_closing:
            return False
        if self.is_maximized():
            self.unmaximize()
            self._enforce_programmatic_default_size()
        return False

    def _on_size_property_notify(self, *_args: object) -> None:
        if self._in_programmatic_resize or not self.get_visible() or self._is_closing:
            return
        if GLib.get_monotonic_time() <= self._unmaximize_guard_until_us:
            return
        cw, ch = self.get_default_size()
        pw, ph = self._last_programmatic_size
        if cw > 0 and ch > 0 and (abs(cw - pw) > 4 or abs(ch - ph) > 4):
            self._has_user_resized = True

    @classmethod
    def _constrain_renderer_tree(cls, widget: Optional[Gtk.Widget]) -> None:
        if widget is None:
            return
        if isinstance(widget, Gtk.ScrolledWindow):
            widget.set_propagate_natural_width(False)
            widget.set_propagate_natural_height(False)
        elif isinstance(widget, Gtk.Picture):
            widget.set_can_shrink(True)
        child = widget.get_first_child()
        while child is not None:
            cls._constrain_renderer_tree(child)
            child = child.get_next_sibling()

    # ------------------------------------------------------------------
    # Theme, Header, Pager & Footer Metadata Binding
    # ------------------------------------------------------------------

    def _apply_theme(self, is_dark: bool) -> None:
        if is_dark:
            self.add_css_class("v15-dark")
            self._stage_container.add_css_class("lumen-dark")
            self._stage_container.remove_css_class("lumen-light")
        else:
            self.remove_css_class("v15-dark")
            self._stage_container.add_css_class("lumen-light")
            self._stage_container.remove_css_class("lumen-dark")

        self._prev_btn.apply_theme(is_dark)
        self._next_btn.apply_theme(is_dark)
        self._close_btn.apply_theme(is_dark)
        self._primary_btn.apply_theme(is_dark)

        if self._active_view is not None:
            try:
                self._active_view.apply_theme(current_palette(self._store.preferences))
            except Exception:
                pass

    def _on_store_event(self, event: str, _payload: object) -> None:
        if event == "preferences":
            self._apply_theme(V15Motion.is_dark_theme())
            if 0 <= self._active_index < len(self._queue):
                self._refresh_status_meta()

    def _update_header_and_pager(self, item: PreviewItem) -> None:
        title = (item.title or "").strip() or "内容预览"
        self._title_label.set_text(title)
        self._title_label.set_tooltip_text(title)

        total = len(self._queue)
        show_pager = total > 1
        self._pager_box.set_visible(show_pager)
        if show_pager:
            self._counter_label.set_text(f"{self._active_index + 1} / {total}")
            self._prev_btn.set_enabled(self._active_index > 0)
            self._next_btn.set_enabled(self._active_index < total - 1)
        else:
            self._counter_label.set_text("")
        self._refresh_status_meta()

    def _resolve_display_type_label(self, item: PreviewItem) -> str:
        if _is_folder_item(item):
            return "文件夹"
        if _is_zip_item(item):
            return "ZIP 压缩包"
        if _is_csv_item(item):
            return "CSV 表格"
        reg = V15ContentIdentityRegistry.shared()
        if item.clipboard_item is not None and item.file_index is None:
            return reg.identity(item.clipboard_item).display_name
        path = _resolve_candidate_path(item)
        if path:
            ident: ContentIdentity = reg.identity_for_file_path(path)
            if ident.display_name and ident.display_name != "未知文件":
                return ident.display_name
        return item.kind.display_label

    def _refresh_status_meta(self) -> None:
        if self._active_error_message:
            self._status_label.remove_css_class("v15-ql-status")
            self._status_label.add_css_class("v15-ql-status-error")
            self._status_label.set_text(self._active_error_message)
            self._status_label.set_tooltip_text(self._active_error_message)
            return

        self._status_label.remove_css_class("v15-ql-status-error")
        self._status_label.add_css_class("v15-ql-status")
        if not (0 <= self._active_index < len(self._queue)):
            self._status_label.set_text("")
            self._status_label.set_tooltip_text("")
            return

        item = self._queue[self._active_index]
        parts: list[str] = [self._resolve_display_type_label(item)]
        if item.clipboard_item is not None and V15Motion.source_visible():
            src = V15SourceAttribution.display_name(item.clipboard_item)
            if src and src != V15SourceAttribution.UNKNOWN_LABEL:
                parts.append(src)
        size_str = (item.size_label or "").strip()
        if size_str and size_str not in ("未知", "内容预览"):
            parts.append(size_str)

        joined = " · ".join(parts)
        self._status_label.set_text(joined)
        self._status_label.set_tooltip_text(joined)

    # ------------------------------------------------------------------
    # Renderer Mounting, Queue Navigation & Full Resource Cleanup
    # ------------------------------------------------------------------

    def _teardown_active_renderer(self, *, clear_session_cache: bool) -> None:
        self._render_epoch += 1
        self._stop_stage_animation()

        if self._active_view is not None:
            try:
                self._active_view.teardown()
            except Exception:
                pass
            self._active_view = None

        self._active_stage_child = None
        while True:
            child = self._stage_container.get_first_child()
            if child is None:
                break
            self._stage_container.remove(child)

        if clear_session_cache:
            self._session_cache.clear_all()

    def _mount_active_renderer(self, *, animated: bool, auto_play: bool = False) -> None:
        if not (0 <= self._active_index < len(self._queue)):
            return
        item = self._queue[self._active_index]

        self._active_error_message = None
        if self._error_reset_timer_id:
            GLib.source_remove(self._error_reset_timer_id)
            self._error_reset_timer_id = 0

        # Stop previous playback, cancel active parsing, clear secrets & release session cache.
        self._teardown_active_renderer(clear_session_cache=True)
        epoch = self._render_epoch

        self._update_header_and_pager(item)

        palette = current_palette(self._store.preferences)
        ctx = PreviewContext(
            store=self._store,
            cache=self._session_cache,
            palette=palette,
            on_step_queue=lambda delta, should_auto: self.step_queue(delta, auto_play=bool(should_auto)),
            on_select_queue_index=lambda idx: self.select_queue_index(idx, auto_play=False),
            on_toast=lambda msg, ep=epoch: self._handle_renderer_toast(msg, ep),
            on_copy_item=lambda preview_item, ep=epoch: self._execute_copy(preview_item, ep),
            parent_window=self,
        )

        renderer_view = self._registry.make_view(item, ctx)

        # Wrap non-scrolling stack renderers (Audio / Color) in a transparent ScrolledWindow
        # so they fit cleanly inside the 560px rich well without forcing vertical overflow.
        stage_child: Gtk.Widget
        if isinstance(renderer_view, (AudioRendererView, ColorRendererView)):
            scroll = Gtk.ScrolledWindow()
            scroll.set_policy(Gtk.PolicyType.NEVER, Gtk.PolicyType.AUTOMATIC)
            scroll.set_propagate_natural_width(False)
            scroll.set_propagate_natural_height(False)
            scroll.set_hexpand(True)
            scroll.set_vexpand(True)
            scroll.set_child(renderer_view)
            stage_child = scroll
        else:
            stage_child = renderer_view

        self._constrain_renderer_tree(stage_child)
        self._stage_container.append(stage_child)
        self._active_view = renderer_view
        self._active_stage_child = stage_child

        # Continuous audio collection auto-advance (§7.2): only when triggered by track end
        if auto_play and isinstance(renderer_view, AudioRendererView):
            try:
                renderer_view.toggle_play_pause()
            except Exception:
                pass

        if animated and V15Motion.is_enabled() and self.get_mapped():
            self._stage_container.set_opacity(0.25)
            self._animate_stage_opacity(0.25, 1.0, V15QuickLookTokens.SWITCH_DURATION_S)
        else:
            self._stage_container.set_opacity(1.0)

    def select_queue_index(self, idx: int, *, auto_play: bool = False) -> None:
        if not (0 <= idx < len(self._queue)) or idx == self._active_index:
            return
        if self._primary_reset_timer_id:
            GLib.source_remove(self._primary_reset_timer_id)
            self._primary_reset_timer_id = 0
        self._reset_primary_to_idle()

        self._active_index = idx
        nxt_item = self._queue[idx]
        self._apply_target_size(nxt_item)
        self._mount_active_renderer(animated=True, auto_play=auto_play)

    def step_queue(self, delta: int, *, auto_play: bool = False) -> None:
        nxt = self._active_index + delta
        if 0 <= nxt < len(self._queue):
            self.select_queue_index(nxt, auto_play=auto_play)

    # ------------------------------------------------------------------
    # Primary Action (Copy in Library/Local, Paste in Orbit) & Feedback
    # ------------------------------------------------------------------

    @property
    def _idle_primary_label(self) -> str:
        return "粘贴" if self._source == V15QuickLookSource.ORBIT else "复制"

    @property
    def _idle_primary_tooltip(self) -> str:
        return "粘贴到原应用 (Enter)" if self._source == V15QuickLookSource.ORBIT else "复制到剪贴板 (Enter)"

    def _reset_primary_to_idle(self) -> None:
        self._primary_btn.configure(
            title=self._idle_primary_label,
            glyph="copy",
            state="idle",
            tooltip=self._idle_primary_tooltip,
        )

    def _flash_primary_confirmed(self) -> None:
        if self._primary_reset_timer_id:
            GLib.source_remove(self._primary_reset_timer_id)
            self._primary_reset_timer_id = 0
        self._active_error_message = None
        self._refresh_status_meta()
        self._primary_btn.configure(title="已复制", glyph="check", state="confirmed")
        self._primary_reset_timer_id = GLib.timeout_add(
            V15QuickLookTokens.COPY_CONFIRMED_MS,
            self._on_primary_reset_timeout,
        )

    def _on_primary_reset_timeout(self) -> bool:
        self._primary_reset_timer_id = 0
        self._reset_primary_to_idle()
        return False

    def _show_inline_error(self, message: str) -> None:
        if self._error_reset_timer_id:
            GLib.source_remove(self._error_reset_timer_id)
            self._error_reset_timer_id = 0
        if self._primary_reset_timer_id:
            GLib.source_remove(self._primary_reset_timer_id)
            self._primary_reset_timer_id = 0

        self._active_error_message = message
        self._refresh_status_meta()
        self._primary_btn.configure(title="失败", glyph="close_x", state="error")
        self._primary_reset_timer_id = GLib.timeout_add(
            V15QuickLookTokens.COPY_CONFIRMED_MS,
            self._on_primary_reset_timeout,
        )
        self._error_reset_timer_id = GLib.timeout_add(
            V15QuickLookTokens.ERROR_DISPLAY_MS,
            self._on_error_reset_timeout,
        )
        if self.on_toast is not None:
            self.on_toast(message)

    def _on_error_reset_timeout(self) -> bool:
        self._error_reset_timer_id = 0
        self._active_error_message = None
        self._refresh_status_meta()
        return False

    def _handle_renderer_toast(self, message: str, epoch: int) -> None:
        if epoch != self._render_epoch:
            return
        if message.startswith("已复制"):
            self._flash_primary_confirmed()
            if self.on_toast is not None:
                self.on_toast(message)
        elif any(tok in message for tok in ("失败", "错误", "无法")):
            self._show_inline_error(message)
        elif self.on_toast is not None:
            self.on_toast(message)

    def _perform_primary_action(self) -> None:
        if not (0 <= self._active_index < len(self._queue)):
            return
        item = self._queue[self._active_index]
        epoch = self._render_epoch

        if self._source == V15QuickLookSource.ORBIT:
            self._execute_orbit_paste(item, epoch)
            return

        if self._active_view is not None:
            self._active_view.copy_primary_content()
        else:
            self._execute_copy(item, epoch)

    def _execute_copy(self, item: PreviewItem, epoch: int) -> None:
        if epoch != self._render_epoch:
            return
        if item.clipboard_item is not None:
            def _ok() -> None:
                if epoch != self._render_epoch:
                    return
                self._flash_primary_confirmed()
                if self.on_toast is not None:
                    self.on_toast("已复制到剪贴板")

            def _err(exc: Exception) -> None:
                if epoch != self._render_epoch:
                    return
                self._show_inline_error(f"复制失败：{exc}")

            self._store.copy_to_os_clipboard(item.clipboard_item.id, on_success=_ok, on_error=_err)
            return

        if item.local_path and os.path.exists(item.local_path):
            display = self.get_display() or Gdk.Display.get_default()
            if display is not None:
                try:
                    self._store.mark_self_clipboard_write()
                    uri = Gio.File.new_for_path(os.path.abspath(item.local_path)).get_uri() + "\r\n"
                    provider = Gdk.ContentProvider.new_for_bytes(
                        "text/uri-list",
                        GLib.Bytes.new(uri.encode("utf-8")),
                    )
                    display.get_clipboard().set_content(provider)
                    self._flash_primary_confirmed()
                    if self.on_toast is not None:
                        self.on_toast("已复制文件引用")
                    return
                except Exception as exc:
                    self._show_inline_error(f"复制失败：{exc}")
                    return

        if item.inline_text:
            display = self.get_display() or Gdk.Display.get_default()
            if display is not None:
                try:
                    self._store.mark_self_clipboard_write()
                    display.get_clipboard().set(item.inline_text)
                    self._flash_primary_confirmed()
                    if self.on_toast is not None:
                        self.on_toast("已复制到剪贴板")
                    return
                except Exception as exc:
                    self._show_inline_error(f"复制失败：{exc}")
                    return

        self._show_inline_error("复制失败：当前内容不可用")

    def _execute_orbit_paste(self, item: PreviewItem, epoch: int) -> None:
        if item.clipboard_item is None:
            self._execute_copy(item, epoch)
            return
        clip_id = item.clipboard_item.id

        def _ok() -> None:
            if epoch != self._render_epoch:
                return
            on_paste = self._on_orbit_paste_succeeded
            self._flash_primary_confirmed()
            if self._orbit_dismiss_timer_id:
                GLib.source_remove(self._orbit_dismiss_timer_id)
                self._orbit_dismiss_timer_id = 0

            def _complete_handoff() -> bool:
                self._orbit_dismiss_timer_id = 0
                self.close_animated(restore_source_focus=False)
                if on_paste is not None:
                    on_paste(clip_id)
                return False

            if V15Motion.is_enabled():
                self._orbit_dismiss_timer_id = GLib.timeout_add(
                    V15QuickLookTokens.ORBIT_PASTE_DISMISS_MS,
                    _complete_handoff,
                )
            else:
                _complete_handoff()

        def _err(exc: Exception) -> None:
            if epoch != self._render_epoch:
                return
            self._show_inline_error(f"粘贴失败：{exc}")

        self._store.copy_to_os_clipboard(clip_id, on_success=_ok, on_error=_err)

    def _cancel_transient_timers(self) -> None:
        for attr in (
            "_primary_reset_timer_id",
            "_error_reset_timer_id",
            "_orbit_dismiss_timer_id",
            "_enter_watchdog_id",
            "_exit_watchdog_id",
        ):
            tid = getattr(self, attr, 0)
            if tid:
                try:
                    GLib.source_remove(tid)
                except Exception:
                    pass
                setattr(self, attr, 0)

    # ------------------------------------------------------------------
    # Interruptible Frame-Clock Opacity Animators
    # ------------------------------------------------------------------

    def _animate_card_opacity(
        self,
        start: float,
        end: float,
        duration_s: float,
        on_done: Optional[Callable[[], None]] = None,
    ) -> None:
        self._stop_card_animation()
        self._card_anim_from = float(start)
        self._card_anim_to = float(end)
        self._card_anim_start_us = GLib.get_monotonic_time()
        self._card_anim_dur_us = max(1, int(round(duration_s * 1_000_000)))
        self._card_anim_done = on_done
        self._card_anim_tick_id = self._card_box.add_tick_callback(self._on_card_anim_tick)

    def _stop_card_animation(self) -> None:
        if self._card_anim_tick_id:
            try:
                self._card_box.remove_tick_callback(self._card_anim_tick_id)
            except Exception:
                pass
            self._card_anim_tick_id = 0
        self._card_anim_done = None

    def _on_card_anim_tick(self, _widget: Gtk.Widget, _clock: object) -> bool:
        now = GLib.get_monotonic_time()
        raw = max(0.0, min(1.0, (now - self._card_anim_start_us) / float(self._card_anim_dur_us)))
        eased = V15QuickLookTokens.MOTION_CURVE.evaluate(raw)
        self._card_box.set_opacity(self._card_anim_from + (self._card_anim_to - self._card_anim_from) * eased)
        if raw >= 1.0:
            self._card_anim_tick_id = 0
            cb = self._card_anim_done
            self._card_anim_done = None
            if cb is not None:
                cb()
            return False
        return True

    def _animate_stage_opacity(self, start: float, end: float, duration_s: float) -> None:
        self._stop_stage_animation()
        self._stage_anim_from = float(start)
        self._stage_anim_to = float(end)
        self._stage_anim_start_us = GLib.get_monotonic_time()
        self._stage_anim_dur_us = max(1, int(round(duration_s * 1_000_000)))
        self._stage_anim_tick_id = self._stage_container.add_tick_callback(self._on_stage_anim_tick)

    def _stop_stage_animation(self) -> None:
        if self._stage_anim_tick_id:
            try:
                self._stage_container.remove_tick_callback(self._stage_anim_tick_id)
            except Exception:
                pass
            self._stage_anim_tick_id = 0

    def _on_stage_anim_tick(self, _widget: Gtk.Widget, _clock: object) -> bool:
        now = GLib.get_monotonic_time()
        raw = max(0.0, min(1.0, (now - self._stage_anim_start_us) / float(self._stage_anim_dur_us)))
        eased = V15QuickLookTokens.MOTION_CURVE.evaluate(raw)
        self._stage_container.set_opacity(
            self._stage_anim_from + (self._stage_anim_to - self._stage_anim_from) * eased
        )
        if raw >= 1.0:
            self._stage_anim_tick_id = 0
            return False
        return True

    # ------------------------------------------------------------------
    # Keyboard Contract & Local Drag-and-Drop
    # ------------------------------------------------------------------

    @staticmethod
    def _is_editable_focus(widget: Optional[Gtk.Widget]) -> bool:
        if widget is None:
            return False
        if isinstance(widget, (Gtk.Editable, Gtk.Text, Gtk.Entry, Gtk.PasswordEntry)):
            return True
        if isinstance(widget, Gtk.TextView) and widget.get_editable():
            return True
        return False

    @staticmethod
    def _is_interactive_control_focus(widget: Optional[Gtk.Widget]) -> bool:
        if widget is None:
            return False
        return isinstance(
            widget,
            (
                _V15QLNavIconButton,
                _V15QLSecondaryButton,
                _V15QLPrimaryButton,
                Gtk.Button,
                Gtk.ToggleButton,
                Gtk.CheckButton,
                Gtk.Switch,
            ),
        )

    def _on_key_pressed(
        self,
        _ctrl: Gtk.EventControllerKey,
        keyval: int,
        _keycode: int,
        state: Gdk.ModifierType,
    ) -> bool:
        # Esc ALWAYS closes Quick Look and returns focus cleanly to its caller.
        if keyval == Gdk.KEY_Escape:
            self.close_animated(restore_source_focus=True)
            return True

        focus = self.get_focus()
        # Editable inputs (e.g. ZIP password entry) retain full keyboard priority.
        if self._is_editable_focus(focus):
            return False

        ctrl = bool(state & (Gdk.ModifierType.CONTROL_MASK | Gdk.ModifierType.META_MASK))

        if keyval == Gdk.KEY_Left:
            if isinstance(focus, Gtk.Scale):
                return False
            if len(self._queue) > 1:
                self.step_queue(-1)
                return True
            return self._active_view.step_page(-1) if self._active_view is not None else False

        if keyval == Gdk.KEY_Right:
            if isinstance(focus, Gtk.Scale):
                return False
            if len(self._queue) > 1:
                self.step_queue(1)
                return True
            return self._active_view.step_page(1) if self._active_view is not None else False

        if keyval == Gdk.KEY_space:
            if self._is_interactive_control_focus(focus):
                return False
            if self._active_view is not None and self._active_view.toggle_play_pause():
                return True
            self.close_animated(restore_source_focus=True)
            return True

        if keyval in (Gdk.KEY_Return, Gdk.KEY_KP_Enter):
            if self._is_interactive_control_focus(focus):
                return False
            self._perform_primary_action()
            return True

        if keyval in (Gdk.KEY_Page_Up, Gdk.KEY_bracketleft):
            return self._active_view.step_page(-1) if self._active_view is not None else False

        if keyval in (Gdk.KEY_Page_Down, Gdk.KEY_bracketright):
            return self._active_view.step_page(1) if self._active_view is not None else False

        if ctrl and keyval in (Gdk.KEY_plus, Gdk.KEY_equal, Gdk.KEY_KP_Add):
            if self._active_view is not None:
                self._active_view.zoom_in()
            return True

        if ctrl and keyval in (Gdk.KEY_minus, Gdk.KEY_KP_Subtract):
            if self._active_view is not None:
                self._active_view.zoom_out()
            return True

        if ctrl and keyval in (Gdk.KEY_0, Gdk.KEY_KP_0):
            if self._active_view is not None:
                self._active_view.reset_zoom()
            return True

        if ctrl and keyval in (Gdk.KEY_c, Gdk.KEY_C):
            if isinstance(focus, Gtk.TextView) and focus.get_buffer().get_has_selection():
                return False
            if isinstance(focus, Gtk.Label):
                bounds = focus.get_selection_bounds()
                if isinstance(bounds, tuple):
                    if len(bounds) == 3 and bool(bounds[0]) and bounds[1] != bounds[2]:
                        return False
                    if len(bounds) == 2 and bounds[0] != bounds[1]:
                        return False
            self._perform_primary_action()
            return True

        return False

    def _on_files_dropped(self, _target: Gtk.DropTarget, value: object, _x: float, _y: float) -> bool:
        paths: list[str] = []
        if isinstance(value, Gdk.FileList):
            for gfile in value.get_files():
                path = gfile.get_path()
                if path and os.path.exists(path):
                    paths.append(path)
        elif isinstance(value, Gio.File):
            path = value.get_path()
            if path and os.path.exists(path):
                paths.append(path)
        if not paths:
            return False
        self.present_local_files(paths, owner_window=self._owner_window)
        return True

    def _on_close_request(self, _win: Gtk.Window) -> bool:
        self.close_animated(restore_source_focus=True)
        return True
