"""V15 Native Library cardless right Inspector pane (`clamp(330, 48%, 620)`, 380ms collapse).

Implements `docs/architecture/lumen-v15-exact-tokens.md`, `paste-lumen-v15.html`, and `README-Lumen-V15.md`:
- Cardless full-bleed background (`var(--a-bg)`), ZERO outer card border/radius, ZERO large alert boxes.
- Top `48px` toolbar with semantic identity + `[Preview, Pin, Edit, Delete]` (`32×32`, radius `9`, `18px` glyphs).
- Scrollable detail body: Title + single source/relative-time row + rich preview hero (full text,
  syntax-highlighted code well, real image with async hydration, color swatch + HEX/RGB/HSL chips,
  link card with open-in-browser, file/collection listing) + inline text editor (text/link only) +
  minimal necessary metadata grid (`大小` shows `"未知"` when unknown).
- Bottom right-aligned bar (`56px`) with `Enter` keycap hint + compact `88..112 × 34` Copy CTA
  with 1100ms `"已复制"` / `"复制失败"` optical feedback.
- Fixed-width inner host (`locked_layout_width`) clipped by outer width + `+12px` shift & opacity fade
  during `380ms` continuous collapse without squashing content.
"""

from __future__ import annotations

import colorsys
import datetime as dt
import os
from typing import Callable, Optional

from gi.repository import Graphene, Gsk, Pango

from ..api import ClipboardStore
from ..capabilities import Gdk, Gio, GLib, Gtk
from ..models import ClipboardItem, Formatters, decode_data_url_texture, texture_from_bytes
from ..preview_registry import BoundedPreviewCache
from .glyphs import V15GlyphWidget, V15Glyphs
from .identity import ContentFamily, ContentIdentity, V15ContentIdentityRegistry, V15SourceAttribution
from .library_history import _V15MiniSourceIcon
from .library_tokens import V15LibIconButton, V15LibTokens
from .materials import append_rounded_border, append_rounded_shadow, css_gradient_points, make_rounded_rect
from .orbit_rail import highlight_code_pango_markup
from .tokens import ColorRGBA, V15Color, V15Motion, V15ShadowSpec, make_gsk_stop


# ---------------------------------------------------------------------------
# Color Formatting Helpers & Interactive Color Chip
# ---------------------------------------------------------------------------


def _color_formats(color: ColorRGBA) -> list[tuple[str, str]]:
    ri = max(0, min(255, int(round(color.r * 255))))
    gi = max(0, min(255, int(round(color.g * 255))))
    bi = max(0, min(255, int(round(color.b * 255))))
    ai = max(0, min(255, int(round(color.a * 255))))
    hex_str = f"#{ri:02X}{gi:02X}{bi:02X}" if ai >= 255 else f"#{ri:02X}{gi:02X}{bi:02X}{ai:02X}"
    rgb_str = (
        f"rgb({ri}, {gi}, {bi})"
        if ai >= 255
        else f"rgba({ri}, {gi}, {bi}, {color.a:.2f})"
    )
    h, l_val, s = colorsys.rgb_to_hls(color.r, color.g, color.b)
    hsl_str = f"hsl({int(round(h * 360))}, {int(round(s * 100))}%, {int(round(l_val * 100))}%)"
    return [("HEX", hex_str), ("RGB", rgb_str), ("HSL", hsl_str)]


def _format_full_timestamp(ms: int) -> str:
    if ms <= 0:
        return "未知"
    try:
        d = dt.datetime.fromtimestamp(ms / 1000.0)
        return d.strftime("%Y-%m-%d %H:%M")
    except (OSError, OverflowError, ValueError):
        return "未知"


def _format_inspector_size(item: ClipboardItem) -> str:
    if item.kind == "file" and len(item.files) > 1:
        if item.byte_size > 0:
            return f"{len(item.files)} 项 · {Formatters.byte_count(item.byte_size)}"
        return f"{len(item.files)} 项"
    if item.byte_size > 0:
        return Formatters.byte_count(item.byte_size)
    if item.kind in ("text", "link"):
        txt = item.effective_text
        if txt:
            return f"{len(txt)} 字符 · {Formatters.byte_count(len(txt.encode('utf-8')))}"
    return "未知"


# ---------------------------------------------------------------------------
# Compact Optical Copy Button (88..112 × 34, radius 9, 1100ms feedback)
# ---------------------------------------------------------------------------


class _V15InspectorCopyButton(Gtk.Widget):
    """Exact Inspector primary Copy CTA (`88..112 × 34`, gradient `#687bd2 -> #5265ba`)."""

    def __init__(self, on_click: Optional[Callable[[], None]] = None) -> None:
        super().__init__()
        ins = V15LibTokens.Inspector
        self.set_size_request(int(ins.COPY_MIN_WIDTH), int(ins.COPY_HEIGHT))
        self.set_halign(Gtk.Align.END)
        self.set_valign(Gtk.Align.CENTER)
        self.set_focusable(True)
        self.set_accessible_role(Gtk.AccessibleRole.BUTTON)
        self.update_property([Gtk.AccessibleProperty.LABEL], ["复制到系统剪贴板"])
        self.set_tooltip_text("复制到系统剪贴板 (Enter)")

        self.on_click = on_click
        self._state = "idle"  # "idle" | "copied" | "error"
        self._hovered = False
        self._pressed = False
        self._reset_timer_id = 0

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

        key = Gtk.EventControllerKey.new()
        key.connect("key-pressed", self._on_key)
        self.add_controller(key)
        self.connect("notify::has-focus", lambda *_: self.queue_draw())

    def do_dispose(self) -> None:
        if self._reset_timer_id:
            GLib.source_remove(self._reset_timer_id)
            self._reset_timer_id = 0
        Gtk.Widget.do_dispose(self)

    def do_measure(self, orientation: Gtk.Orientation, for_size: int) -> tuple[int, int, int, int]:
        ins = V15LibTokens.Inspector
        if orientation == Gtk.Orientation.HORIZONTAL:
            return (int(ins.COPY_MIN_WIDTH), int(ins.COPY_MAX_WIDTH), -1, -1)
        return (int(ins.COPY_HEIGHT), int(ins.COPY_HEIGHT), -1, -1)

    def show_feedback(self, success: bool) -> None:
        if self._reset_timer_id:
            GLib.source_remove(self._reset_timer_id)
            self._reset_timer_id = 0
        self._state = "copied" if success else "error"
        self.queue_draw()
        self._reset_timer_id = GLib.timeout_add(
            V15LibTokens.Inspector.COPY_FEEDBACK_RESET_MS,
            self._reset_state,
        )

    def reset_immediate(self) -> None:
        if self._reset_timer_id:
            GLib.source_remove(self._reset_timer_id)
            self._reset_timer_id = 0
        if self._state != "idle":
            self._state = "idle"
            self.queue_draw()

    def _reset_state(self) -> bool:
        self._reset_timer_id = 0
        self._state = "idle"
        self.queue_draw()
        return False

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

    def _on_key(self, _c: Gtk.EventControllerKey, keyval: int, _kc: int, _st: Gdk.ModifierType) -> bool:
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
        ins = V15LibTokens.Inspector
        r = ins.COPY_CORNER_RADIUS
        rect = Graphene.Rect().init(0.0, 0.0, w, h)
        rr = make_rounded_rect(0.0, 0.0, w, h, r)

        snapshot.save()
        if self._pressed:
            cx, cy = w * 0.5, h * 0.5
            snapshot.translate(Graphene.Point().init(cx, cy))
            snapshot.scale(0.95, 0.95)
            snapshot.translate(Graphene.Point().init(-cx, -cy))

        if self._state == "copied":
            bg_shadow = V15ShadowSpec(0.0, 3.0, 10.0, ins.COPY_SUCCESS_BG.scaled_alpha(0.28))
            append_rounded_shadow(snapshot, 0.0, 0.0, w, h, r, bg_shadow)
            snapshot.push_rounded_clip(rr)
            snapshot.append_color(ins.COPY_SUCCESS_BG.to_gdk(), rect)
            snapshot.pop()
            glyph = "check"
            label = "已复制"
        elif self._state == "error":
            bg_shadow = V15ShadowSpec(0.0, 3.0, 10.0, ins.COPY_ERROR_BG.scaled_alpha(0.28))
            append_rounded_shadow(snapshot, 0.0, 0.0, w, h, r, bg_shadow)
            snapshot.push_rounded_clip(rr)
            snapshot.append_color(ins.COPY_ERROR_BG.to_gdk(), rect)
            snapshot.pop()
            glyph = "close"
            label = "复制失败"
        else:
            bg_shadow = V15ShadowSpec(0.0, 3.0, 10.0, V15Color.hex("#5265ba36"))
            append_rounded_shadow(snapshot, 0.0, 0.0, w, h, r, bg_shadow)
            snapshot.push_rounded_clip(rr)
            c0 = ins.COPY_HOVER_GRAD_START if self._hovered else ins.COPY_GRAD_START
            c1 = ins.COPY_HOVER_GRAD_END if self._hovered else ins.COPY_GRAD_END
            p0, p1 = css_gradient_points(180.0, w, h)
            snapshot.append_linear_gradient(rect, p0, p1, [make_gsk_stop(0.0, c0), make_gsk_stop(1.0, c1)])
            snapshot.pop()
            glyph = "copy"
            label = "复制"

        if self.has_visible_focus():
            append_rounded_border(snapshot, -1.0, -1.0, w + 2.0, h + 2.0, r + 1.0, 2.0, V15Color.hex("#6c9eff"))

        white = ColorRGBA(1.0, 1.0, 1.0, 1.0)
        layout = Pango.Layout.new(self.get_pango_context())
        layout.set_font_description(Pango.FontDescription.from_string(f"Sans Semi-Bold {ins.COPY_FONT_SIZE:.1f}px"))
        layout.set_text(label, -1)
        _, log = layout.get_pixel_extents()

        gs = ins.COPY_GLYPH_SIZE
        total_w = gs + ins.COPY_GAP + float(log.width)
        start_x = (w - total_w) * 0.5

        snapshot.save()
        snapshot.translate(Graphene.Point().init(start_x, (h - gs) * 0.5))
        V15Glyphs.append_action(snapshot, glyph, size=gs, color=white, stroke_width=1.8)
        snapshot.restore()

        snapshot.save()
        snapshot.translate(
            Graphene.Point().init(
                start_x + gs + ins.COPY_GAP - float(log.x),
                (h - float(log.height)) * 0.5 - float(log.y),
            )
        )
        snapshot.append_layout(layout, white.to_gdk())
        snapshot.restore()

        snapshot.restore()


# ---------------------------------------------------------------------------
# Rounded Preview Well Containers
# ---------------------------------------------------------------------------


class _V15RoundedWell(Gtk.Widget):
    """Clean cardless-compatible inner preview well (`radius: 12`) for text/code/image/files."""

    def __init__(self, child: Gtk.Widget, *, bg: ColorRGBA, border: Optional[ColorRGBA] = None, radius: float = 12.0) -> None:
        super().__init__()
        self.set_layout_manager(Gtk.BinLayout())
        self.set_hexpand(True)
        self.set_vexpand(False)
        self._bg = bg
        self._border = border
        self._radius = float(radius)
        self._child: Optional[Gtk.Widget] = child
        self._child.set_parent(self)

    def do_dispose(self) -> None:
        if self._child is not None:
            self._child.unparent()
            self._child = None
        Gtk.Widget.do_dispose(self)

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 6.0 or h < 6.0:
            return
        rr = make_rounded_rect(0.0, 0.0, w, h, self._radius)
        snapshot.push_rounded_clip(rr)
        snapshot.append_color(self._bg.to_gdk(), Graphene.Rect().init(0.0, 0.0, w, h))
        if self._child is not None:
            self.snapshot_child(self._child, snapshot)
        snapshot.pop()
        if self._border is not None and self._border.a > 0.004:
            append_rounded_border(snapshot, 0.0, 0.0, w, h, self._radius, 1.0, self._border)


class _V15InspectorColorSwatch(Gtk.Widget):
    def __init__(self, color: ColorRGBA, label: str) -> None:
        super().__init__()
        self._color = color
        self._label = label
        self.set_size_request(-1, 112)
        self.set_hexpand(True)

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 10.0 or h < 10.0:
            return
        rr = make_rounded_rect(0.0, 0.0, w, h, 12.0)
        snapshot.push_rounded_clip(rr)
        snapshot.append_color(self._color.to_gdk(), Graphene.Rect().init(0.0, 0.0, w, h))
        snapshot.pop()
        append_rounded_border(snapshot, 0.0, 0.0, w, h, 12.0, 1.0, ColorRGBA(0.0, 0.0, 0.0, 0.09))

        lum = V15Color.relative_luminance(self._color)
        fg = ColorRGBA(0.10, 0.14, 0.22, 0.90) if lum > 0.52 else ColorRGBA(1.0, 1.0, 1.0, 0.95)
        layout = Pango.Layout.new(self.get_pango_context())
        layout.set_font_description(Pango.FontDescription.from_string("Monospace Bold 14px"))
        layout.set_text(self._label, -1)
        _, log = layout.get_pixel_extents()
        snapshot.save()
        snapshot.translate(Graphene.Point().init(14.0 - float(log.x), h - 14.0 - float(log.height) - float(log.y)))
        snapshot.append_layout(layout, fg.to_gdk())
        snapshot.restore()


class _V15InspectorToolbarRow(Gtk.Widget):
    """Deterministic Inspector top bar that reserves fixed width for all 4 action icons.

    Compresses/ellipsizes the left type label first so `eye / pin / edit / trash`
    can NEVER clip off the right edge (including at 1004px minimum window width),
    and stacks onto two rows automatically if allocated narrower than 219px.
    """

    def __init__(self, left_box: Gtk.Widget, actions_box: Gtk.Widget, actions_width: int, row_height: int) -> None:
        super().__init__()
        self.set_hexpand(True)
        self.set_vexpand(False)
        self.set_overflow(Gtk.Overflow.HIDDEN)
        self._left: Optional[Gtk.Widget] = left_box
        self._actions: Optional[Gtk.Widget] = actions_box
        self._actions_w = int(actions_width)
        self._row_h = int(row_height)
        self._gap = 8
        self._left.set_parent(self)
        self._actions.set_parent(self)

    def do_dispose(self) -> None:
        if self._left is not None:
            self._left.unparent()
            self._left = None
        if self._actions is not None:
            self._actions.unparent()
            self._actions = None
        Gtk.Widget.do_dispose(self)

    def _should_stack(self, avail_width: int) -> bool:
        return avail_width > 0 and avail_width < (self._actions_w + self._gap + 68)

    def do_measure(self, orientation: Gtk.Orientation, for_size: int) -> tuple[int, int, int, int]:
        if orientation == Gtk.Orientation.HORIZONTAL:
            return (self._actions_w, self._actions_w + 120, -1, -1)
        if self._should_stack(for_size):
            stacked_h = 32 + 4 + 34
            return (stacked_h, stacked_h, -1, -1)
        return (self._row_h, self._row_h, -1, -1)

    def do_size_allocate(self, width: int, height: int, baseline: int) -> None:
        if width <= 0 or height <= 0 or self._left is None or self._actions is None:
            return
        act_w = min(self._actions_w, width)
        if self._should_stack(width):
            row1_h = min(32, height)
            row2_y = min(height, row1_h + 4)
            row2_h = max(1, height - row2_y)
            self._left.measure(Gtk.Orientation.HORIZONTAL, row1_h)
            self._left.measure(Gtk.Orientation.VERTICAL, width)
            self._left.allocate(width, row1_h, baseline, None)
            self._actions.measure(Gtk.Orientation.HORIZONTAL, row2_h)
            self._actions.measure(Gtk.Orientation.VERTICAL, act_w)
            t_act = Gsk.Transform.new().translate(Graphene.Point().init(0.0, float(row2_y)))
            self._actions.allocate(act_w, row2_h, baseline, t_act)
            return

        left_w = max(0, width - act_w - self._gap)
        self._left.measure(Gtk.Orientation.HORIZONTAL, height)
        self._left.measure(Gtk.Orientation.VERTICAL, left_w)
        self._left.allocate(left_w, height, baseline, None)

        act_h = min(int(V15LibTokens.Inspector.TOOLBAR_BUTTON_SIZE), height)
        act_x = max(0.0, float(width - act_w))
        act_y = max(0.0, (float(height) - float(act_h)) * 0.5)
        self._actions.measure(Gtk.Orientation.HORIZONTAL, act_h)
        self._actions.measure(Gtk.Orientation.VERTICAL, act_w)
        t_act = Gsk.Transform.new().translate(Graphene.Point().init(act_x, act_y))
        self._actions.allocate(act_w, act_h, baseline, t_act)


# ---------------------------------------------------------------------------
# Cardless Right Inspector Pane
# ---------------------------------------------------------------------------


class V15LibraryInspectorView(Gtk.Widget):
    """Cardless V15 Inspector (`background: var(--a-bg)`, zero outer border/radius, 380ms collapse)."""

    def __init__(
        self,
        *,
        on_preview: Optional[Callable[[], None]] = None,
        on_toggle_pin: Optional[Callable[[], None]] = None,
        on_delete: Optional[Callable[[], None]] = None,
        on_copy: Optional[Callable[[], None]] = None,
        on_copy_literal: Optional[Callable[[str, str], None]] = None,
        on_save_edit: Optional[Callable[[str, str], None]] = None,
        on_batch_preview: Optional[Callable[[], None]] = None,
        on_batch_pin: Optional[Callable[[], None]] = None,
        on_batch_copy: Optional[Callable[[], None]] = None,
        on_batch_delete: Optional[Callable[[], None]] = None,
    ) -> None:
        super().__init__()
        self.set_vexpand(True)
        self.set_hexpand(False)
        self.set_overflow(Gtk.Overflow.HIDDEN)
        self.set_accessible_role(Gtk.AccessibleRole.REGION)
        self.update_property([Gtk.AccessibleProperty.LABEL], ["记录详情"])

        self.on_preview = on_preview
        self.on_toggle_pin = on_toggle_pin
        self.on_delete = on_delete
        self.on_copy = on_copy
        self.on_copy_literal = on_copy_literal
        self.on_save_edit = on_save_edit
        self.on_batch_preview = on_batch_preview
        self.on_batch_pin = on_batch_pin
        self.on_batch_copy = on_batch_copy
        self.on_batch_delete = on_batch_delete

        self._is_dark = V15Motion.is_dark_theme()
        self._collapse_progress = 1.0
        self._locked_layout_width = float(V15LibTokens.Layout.INSPECTOR_MIN_WIDTH)

        self._selected_items: list[ClipboardItem] = []
        self._active_item: Optional[ClipboardItem] = None
        self._is_editing = False
        self._render_token = 0
        self._edit_text_view: Optional[Gtk.TextView] = None
        self._image_picture: Optional[Gtk.Picture] = None

        ins = V15LibTokens.Inspector

        # Inner fixed-width host prevents text re-wrapping during 380ms collapse
        self._inner = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=0)
        self._inner.set_parent(self)

        # 1. Top 48px toolbar: deterministic fixed-width 4-icon container on the right
        #    (预览 / 固定 / 编辑 / 移除); left type label compresses/ellipsizes first so
        #    all 4 icons stay 100% visible at 1004px and narrower windows.
        self._left_type_box = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=8)
        self._left_type_box.set_valign(Gtk.Align.CENTER)
        self._left_type_box.set_hexpand(True)
        self._left_type_box.set_overflow(Gtk.Overflow.HIDDEN)

        self._type_glyph = V15GlyphWidget(size=ins.TOOLBAR_TYPE_GLYPH_SIZE, action_name="file", color=V15LibTokens.LIGHT.muted)
        self._type_lbl = Gtk.Label(label="预览")
        self._type_lbl.add_css_class("v15-lib-section-title")
        self._type_lbl.set_xalign(0.0)
        self._type_lbl.set_hexpand(True)
        self._type_lbl.set_single_line_mode(True)
        self._type_lbl.set_width_chars(1)
        self._type_lbl.set_max_width_chars(12)
        self._type_lbl.set_ellipsize(Pango.EllipsizeMode.END)
        self._left_type_box.append(self._type_glyph)
        self._left_type_box.append(self._type_lbl)

        actions_w = 4 * int(ins.TOOLBAR_BUTTON_SIZE) + 3 * int(ins.TOOLBAR_GAP)
        self._actions_box = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=int(ins.TOOLBAR_GAP))
        self._actions_box.set_valign(Gtk.Align.CENTER)
        self._actions_box.set_halign(Gtk.Align.END)
        self._actions_box.set_hexpand(False)
        self._actions_box.set_homogeneous(True)
        self._actions_box.set_size_request(actions_w, int(ins.TOOLBAR_BUTTON_SIZE))
        self._preview_btn = V15LibIconButton(
            "eye",
            size=int(ins.TOOLBAR_BUTTON_SIZE),
            glyph_size=ins.TOOLBAR_GLYPH_SIZE,
            radius=ins.TOOLBAR_BUTTON_RADIUS,
            tooltip="快速预览 (Space)",
            on_click=lambda: self.on_preview() if self.on_preview else None,
        )
        self._pin_btn = V15LibIconButton(
            "pin",
            size=int(ins.TOOLBAR_BUTTON_SIZE),
            glyph_size=ins.TOOLBAR_GLYPH_SIZE,
            radius=ins.TOOLBAR_BUTTON_RADIUS,
            tooltip="固定 / 取消固定",
            on_click=lambda: self.on_toggle_pin() if self.on_toggle_pin else None,
        )
        self._edit_btn = V15LibIconButton(
            "edit",
            size=int(ins.TOOLBAR_BUTTON_SIZE),
            glyph_size=ins.TOOLBAR_GLYPH_SIZE,
            radius=ins.TOOLBAR_BUTTON_RADIUS,
            tooltip="编辑文本",
            on_click=self.toggle_edit_mode,
        )
        self._delete_btn = V15LibIconButton(
            "trash",
            size=int(ins.TOOLBAR_BUTTON_SIZE),
            glyph_size=ins.TOOLBAR_GLYPH_SIZE,
            radius=ins.TOOLBAR_BUTTON_RADIUS,
            tooltip="移除记录 (Delete)",
            is_danger=True,
            on_click=lambda: self.on_delete() if self.on_delete else None,
        )
        for btn in (self._preview_btn, self._pin_btn, self._edit_btn, self._delete_btn):
            self._actions_box.append(btn)

        self._toolbar = _V15InspectorToolbarRow(
            self._left_type_box,
            self._actions_box,
            actions_width=actions_w,
            row_height=int(ins.TOOLBAR_HEIGHT),
        )
        self._toolbar.set_margin_start(int(ins.TOOLBAR_PADDING_H))
        self._toolbar.set_margin_end(int(ins.TOOLBAR_PADDING_H))
        self._inner.append(self._toolbar)

        # 1px functional divider under toolbar
        self._top_sep = Gtk.Separator(orientation=Gtk.Orientation.HORIZONTAL)
        self._inner.append(self._top_sep)

        # 2. Scrollable detail body
        # Use AUTOMATIC horizontal policy + min_content_width=0 so wide children inside
        # `_body_box` can NEVER force `self._inner` wider than Inspector's allocated width
        # and clip the rightmost toolbar action button (`移除` / trash).
        self._scroll = Gtk.ScrolledWindow()
        self._scroll.set_policy(Gtk.PolicyType.AUTOMATIC, Gtk.PolicyType.AUTOMATIC)
        self._scroll.set_hexpand(True)
        self._scroll.set_vexpand(True)
        self._scroll.set_min_content_width(0)
        self._scroll.set_propagate_natural_width(False)

        self._body_box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=14)
        self._body_box.set_hexpand(True)
        self._body_box.set_margin_top(16)
        self._body_box.set_margin_bottom(20)
        self._body_box.set_margin_start(int(ins.CONTENT_PADDING_H))
        self._body_box.set_margin_end(int(ins.CONTENT_PADDING_H))
        self._scroll.set_child(self._body_box)
        self._inner.append(self._scroll)

        # 3. Bottom divider + right-aligned Copy bar (56px)
        self._bottom_sep = Gtk.Separator(orientation=Gtk.Orientation.HORIZONTAL)
        self._inner.append(self._bottom_sep)

        self._bottom_bar = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=10)
        self._bottom_bar.set_size_request(-1, int(ins.BOTTOM_BAR_HEIGHT))
        self._bottom_bar.set_margin_start(int(ins.CONTENT_PADDING_H))
        self._bottom_bar.set_margin_end(int(ins.CONTENT_PADDING_H))
        self._bottom_bar.set_valign(Gtk.Align.CENTER)

        spacer = Gtk.Box()
        spacer.set_hexpand(True)
        self._enter_hint = Gtk.Label(label="Enter")
        self._enter_hint.add_css_class("v15-lib-keycap")
        self._enter_hint.set_valign(Gtk.Align.CENTER)

        self._copy_btn = _V15InspectorCopyButton(on_click=lambda: self.on_copy() if self.on_copy else None)

        self._bottom_bar.append(spacer)
        self._bottom_bar.append(self._enter_hint)
        self._bottom_bar.append(self._copy_btn)
        self._inner.append(self._bottom_bar)

        self.set_selection([])

    def do_dispose(self) -> None:
        self._render_token += 1
        if self._inner is not None:
            self._inner.unparent()
            self._inner = None  # type: ignore[assignment]
        Gtk.Widget.do_dispose(self)

    def do_size_allocate(self, width: int, height: int, baseline: int) -> None:
        if self._inner is None or width <= 0 or height <= 0:
            return
        # When fully expanded, match exact allocated width so right-side toolbar buttons
        # (preview/pin/edit/trash) can NEVER clip past the window edge; lock width only
        # while the 380ms collapse animation slides the pane closed.
        if self._collapse_progress >= 0.99:
            inner_w = width
        else:
            inner_w = max(width, int(round(self._locked_layout_width)))

        self._inner.measure(Gtk.Orientation.HORIZONTAL, height)
        self._inner.measure(Gtk.Orientation.VERTICAL, inner_w)
        shift_x = (1.0 - self._collapse_progress) * V15LibTokens.Layout.PANE_COLLAPSE_SHIFT_X
        t = Gsk.Transform.new().translate(Graphene.Point().init(shift_x, 0.0)) if abs(shift_x) > 0.1 else None
        self._inner.allocate(inner_w, height, baseline, t)

    def do_measure(self, orientation: Gtk.Orientation, for_size: int) -> tuple[int, int, int, int]:
        if orientation == Gtk.Orientation.HORIZONTAL:
            return (0, int(round(self._locked_layout_width)), -1, -1)
        if self._inner is not None:
            return self._inner.measure(orientation, for_size)
        return (0, 0, -1, -1)

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 1.0 or h < 1.0:
            return
        p = V15LibTokens.palette(self._is_dark)
        # Cardless: seamless var(--a-bg), zero card border or rounded shell
        snapshot.append_color(p.bg.to_gdk(), Graphene.Rect().init(0.0, 0.0, w, h))
        if self._inner is not None and self._collapse_progress > 0.01:
            if self._collapse_progress < 0.995:
                snapshot.push_opacity(max(0.0, min(1.0, self._collapse_progress)))
                self.snapshot_child(self._inner, snapshot)
                snapshot.pop()
            else:
                self.snapshot_child(self._inner, snapshot)

    @property
    def is_editing(self) -> bool:
        return self._is_editing

    def set_locked_layout_width(self, width: float, *, queue: bool = True) -> None:
        clamped = max(float(V15LibTokens.Layout.INSPECTOR_MIN_WIDTH), float(width))
        if abs(clamped - self._locked_layout_width) > 0.5:
            self._locked_layout_width = clamped
            if queue:
                self.queue_allocate()

    def set_collapse_progress(self, progress: float) -> None:
        clamped = max(0.0, min(1.0, float(progress)))
        self._collapse_progress = clamped
        collapsed = clamped <= 0.02
        if collapsed:
            root = self.get_root()
            if isinstance(root, Gtk.Window):
                foc = root.get_focus()
                if foc is not None and (foc is self or foc.is_ancestor(self)):
                    root.set_focus(None)
        self.set_can_target(not collapsed)
        self.set_sensitive(not collapsed)
        self.queue_allocate()
        self.queue_draw()

    def show_copy_feedback(self, success: bool) -> None:
        self._copy_btn.show_feedback(success)

    def apply_theme(self, is_dark: bool) -> None:
        self._is_dark = bool(is_dark)
        for btn in (self._preview_btn, self._pin_btn, self._edit_btn, self._delete_btn):
            btn.apply_theme(self._is_dark)
        self._rebuild_view(preserve_edit=self._is_editing)
        self.queue_draw()

    def set_selection(self, items: list[ClipboardItem]) -> None:
        prev_id = self._active_item.id if self._active_item is not None else None
        self._selected_items = list(items)
        new_active = items[0] if len(items) == 1 else None
        same_item = (new_active is not None and prev_id == new_active.id)
        self._active_item = new_active
        if not same_item:
            self._is_editing = False
            self._copy_btn.reset_immediate()
        self._rebuild_view(preserve_edit=(same_item and self._is_editing))

    def can_edit_active(self) -> bool:
        return (
            self._active_item is not None
            and len(self._selected_items) == 1
            and self._active_item.kind in ("text", "link")
        )

    def toggle_edit_mode(self) -> None:
        if not self.can_edit_active():
            return
        self._is_editing = not self._is_editing
        self._rebuild_view(preserve_edit=self._is_editing)
        if self._is_editing and self._edit_text_view is not None:
            self._edit_text_view.grab_focus()

    def cancel_edit(self) -> None:
        if self._is_editing:
            root = self.get_root()
            if isinstance(root, Gtk.Window):
                foc = root.get_focus()
                if foc is not None and self._edit_text_view is not None and (foc is self._edit_text_view or foc.is_ancestor(self._edit_text_view)):
                    root.set_focus(None)
            self._is_editing = False
            self._rebuild_view(preserve_edit=False)

    def _commit_edit(self) -> None:
        if not self._is_editing or self._active_item is None or self._edit_text_view is None:
            return
        buf = self._edit_text_view.get_buffer()
        start = buf.get_start_iter()
        end = buf.get_end_iter()
        new_text = buf.get_text(start, end, True)
        if not new_text.strip():
            return
        item_id = self._active_item.id
        self._is_editing = False
        if self.on_save_edit is not None:
            self.on_save_edit(item_id, new_text)

    def _clear_body(self) -> None:
        c = self._body_box.get_first_child()
        while c is not None:
            nxt = c.get_next_sibling()
            self._body_box.remove(c)
            c = nxt
        self._edit_text_view = None
        self._image_picture = None

    def _rebuild_view(self, *, preserve_edit: bool) -> None:
        self._render_token += 1
        token = self._render_token
        self._clear_body()
        p = V15LibTokens.palette(self._is_dark)

        # Empty selection
        if not self._selected_items:
            self._type_glyph.set_action("file", p.muted, stroke_width=1.65)
            self._type_lbl.set_text("预览")
            for btn in (self._preview_btn, self._pin_btn, self._edit_btn, self._delete_btn):
                btn.set_active(False)
                btn.set_enabled(False)
            self._bottom_sep.set_visible(False)
            self._bottom_bar.set_visible(False)

            empty = Gtk.Label(label="选择一条记录查看详情")
            empty.add_css_class("v15-lib-page-sub")
            empty.set_halign(Gtk.Align.CENTER)
            empty.set_valign(Gtk.Align.CENTER)
            empty.set_margin_top(96)
            self._body_box.append(empty)
            return

        # Multi-selection summary
        if len(self._selected_items) > 1:
            count = len(self._selected_items)
            all_pinned = all(it.pinned for it in self._selected_items)
            self._type_glyph.set_action("list", p.accent, stroke_width=1.65)
            self._type_lbl.set_text(f"已选择 {count} 项")
            for btn in (self._preview_btn, self._pin_btn, self._edit_btn, self._delete_btn):
                btn.set_active(False)
                btn.set_enabled(False)
            self._bottom_sep.set_visible(False)
            self._bottom_bar.set_visible(False)

            title = Gtk.Label(label=f"已选择 {count} 条剪贴板记录")
            title.add_css_class("v15-lib-inspector-title")
            title.set_xalign(0.0)
            title.set_margin_top(24)

            sub = Gtk.Label(label="可批量快速预览、固定、复制文本或统一移除。")
            sub.add_css_class("v15-lib-page-sub")
            sub.set_xalign(0.0)
            sub.set_wrap(True)

            btn_col = Gtk.FlowBox()
            btn_col.set_selection_mode(Gtk.SelectionMode.NONE)
            btn_col.set_row_spacing(6)
            btn_col.set_column_spacing(8)
            btn_col.set_min_children_per_line(1)
            btn_col.set_max_children_per_line(4)
            btn_col.set_margin_top(12)

            b_prev = Gtk.Button(label="预览所选")
            b_prev.add_css_class("v15-lib-secondary-btn")
            b_prev.connect("clicked", lambda _b: self.on_batch_preview() if self.on_batch_preview else None)

            b_pin = Gtk.Button(label="取消固定" if all_pinned else "固定所选")
            b_pin.add_css_class("v15-lib-secondary-btn")
            b_pin.connect("clicked", lambda _b: self.on_batch_pin() if self.on_batch_pin else None)

            b_copy = Gtk.Button(label="批量复制")
            b_copy.add_css_class("v15-lib-secondary-btn")
            b_copy.connect("clicked", lambda _b: self.on_batch_copy() if self.on_batch_copy else None)

            b_del = Gtk.Button(label="移除所选")
            b_del.add_css_class("v15-lib-danger-btn")
            b_del.connect("clicked", lambda _b: self.on_batch_delete() if self.on_batch_delete else None)

            for b in (b_prev, b_pin, b_copy, b_del):
                btn_col.append(b)

            self._body_box.append(title)
            self._body_box.append(sub)
            self._body_box.append(btn_col)
            return

        # Single item detail
        item = self._selected_items[0]
        ident = V15ContentIdentityRegistry.shared().identity(item)
        editable = item.kind in ("text", "link")
        self._is_editing = bool(preserve_edit and editable)

        self._type_glyph.set_identity(ident, is_dark=self._is_dark)
        self._type_lbl.set_text(ident.display_name)
        self._preview_btn.set_enabled(True)
        self._pin_btn.set_enabled(True)
        self._pin_btn.set_active(bool(item.pinned))
        self._edit_btn.set_enabled(editable)
        self._edit_btn.set_active(self._is_editing)
        self._delete_btn.set_enabled(True)

        self._bottom_sep.set_visible(not self._is_editing)
        self._bottom_bar.set_visible(not self._is_editing)

        # Title (20px semibold, selectable)
        title_text = self._extract_inspector_title(item, ident)
        title_lbl = Gtk.Label(label=title_text)
        title_lbl.add_css_class("v15-lib-inspector-title")
        title_lbl.set_xalign(0.0)
        title_lbl.set_hexpand(True)
        title_lbl.set_width_chars(1)
        title_lbl.set_max_width_chars(32)
        title_lbl.set_wrap(True)
        title_lbl.set_wrap_mode(Pango.WrapMode.WORD_CHAR)
        title_lbl.set_selectable(True)
        self._body_box.append(title_lbl)

        # Single source + relative time row (respects source_visible toggle)
        meta_row = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=6)
        meta_row.set_valign(Gtk.Align.CENTER)
        if V15Motion.source_visible():
            src_icon = _V15MiniSourceIcon()
            gicon = V15SourceAttribution.system_icon(item)
            src_icon.set_paintable(
                V15SourceAttribution.resolve_icon_paintable(gicon, 16, self.get_scale_factor()) if gicon else None
            )
            src_name = V15SourceAttribution.display_name(item)
            meta_row.append(src_icon)
            meta_lbl = Gtk.Label(label=f"{src_name} · {item.relative_time}")
        else:
            meta_lbl = Gtk.Label(label=item.relative_time)
        meta_lbl.add_css_class("v15-lib-page-sub")
        meta_lbl.set_xalign(0.0)
        meta_lbl.set_hexpand(True)
        meta_lbl.set_width_chars(1)
        meta_lbl.set_ellipsize(Pango.EllipsizeMode.END)
        meta_row.append(meta_lbl)
        self._body_box.append(meta_row)

        # Inline editor OR rich preview hero
        if self._is_editing:
            self._append_inline_editor(item, p)
        else:
            self._append_preview_hero(item, ident, p, token)

        # Minimal necessary metadata grid
        self._append_metadata_grid(item, ident)

        # Async hydrate full text when text item is truncated or preview-only
        if item.kind in ("text", "link") and (item.text is None or item.text_truncated):
            item_id = item.id

            def _on_hydrated(detailed: Optional[ClipboardItem]) -> None:
                if token != self._render_token or detailed is None or detailed.id != item_id:
                    return
                if self._active_item is not None and self._active_item.id == item_id:
                    if detailed.text and detailed.text != self._active_item.text:
                        self._active_item = detailed
                        self._selected_items = [detailed]
                        if not self._is_editing:
                            self._rebuild_view(preserve_edit=False)

            ClipboardStore.shared().hydrate_item_detail(item_id, _on_hydrated)

    @staticmethod
    def _extract_inspector_title(item: ClipboardItem, ident: ContentIdentity) -> str:
        if item.files:
            if len(item.files) > 1:
                return f"{os.path.basename(item.files[0])} 等 {len(item.files)} 项"
            return os.path.basename(item.files[0]) or item.display_title
        if item.kind == "image":
            if item.width > 0 and item.height > 0:
                return f"图片 · {item.width} × {item.height}"
            return item.preview or "剪贴板图片"
        if ident.family == ContentFamily.LINK or item.kind == "link":
            return item.display_title or ident.display_name
        txt = (item.effective_text or item.preview or "").strip()
        if txt:
            first = txt.splitlines()[0].strip()
            if first:
                return first[:120] + ("…" if len(first) > 120 else "")
        return item.display_title or ident.display_name

    def _append_inline_editor(self, item: ClipboardItem, p: object) -> None:
        tv = Gtk.TextView()
        tv.add_css_class("v15-lib-editor-view")
        tv.set_wrap_mode(Gtk.WrapMode.WORD_CHAR)
        tv.set_left_margin(10)
        tv.set_right_margin(10)
        tv.set_top_margin(10)
        tv.set_bottom_margin(10)
        tv.get_buffer().set_text(item.effective_text or "")

        key = Gtk.EventControllerKey.new()
        key.connect("key-pressed", self._on_editor_key)
        tv.add_controller(key)
        self._edit_text_view = tv

        sw = Gtk.ScrolledWindow()
        sw.set_policy(Gtk.PolicyType.NEVER, Gtk.PolicyType.AUTOMATIC)
        sw.set_min_content_width(0)
        sw.set_propagate_natural_width(False)
        sw.set_min_content_height(180)
        sw.set_max_content_height(340)
        sw.set_child(tv)

        well = _V15RoundedWell(sw, bg=V15LibTokens.palette(self._is_dark).panel, border=V15LibTokens.palette(self._is_dark).accent, radius=10.0)
        self._body_box.append(well)

        bar = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=8)
        bar.set_halign(Gtk.Align.END)

        hint = Gtk.Label(label="Ctrl+Enter 保存 · Esc 取消")
        hint.add_css_class("v15-lib-muted")
        hint.set_valign(Gtk.Align.CENTER)
        hint.set_margin_end(6)

        cancel_btn = Gtk.Button(label="取消")
        cancel_btn.add_css_class("v15-lib-secondary-btn")
        cancel_btn.connect("clicked", lambda _b: self.cancel_edit())

        save_btn = Gtk.Button(label="保存修改")
        save_btn.add_css_class("v15-lib-primary-btn")
        save_btn.connect("clicked", lambda _b: self._commit_edit())

        bar.append(hint)
        bar.append(cancel_btn)
        bar.append(save_btn)
        self._body_box.append(bar)

    def _on_editor_key(self, _ctrl: Gtk.EventControllerKey, keyval: int, _kc: int, state: Gdk.ModifierType) -> bool:
        ctrl = bool(state & Gdk.ModifierType.CONTROL_MASK)
        if ctrl and keyval in (Gdk.KEY_Return, Gdk.KEY_KP_Enter):
            self._commit_edit()
            return True
        if keyval == Gdk.KEY_Escape:
            self.cancel_edit()
            return True
        return False

    def _append_preview_hero(self, item: ClipboardItem, ident: ContentIdentity, p: object, token: int) -> None:
        pal = V15LibTokens.palette(self._is_dark)

        # 1. Color item: big swatch + HEX / RGB / HSL copy chips
        if ident.family == ContentFamily.COLOR:
            col = V15Color.parse_any(item.effective_text) or V15Color.hex("#4e79c4")
            swatch = _V15InspectorColorSwatch(col, item.effective_text.strip().upper())
            self._body_box.append(swatch)

            chips_flow = Gtk.FlowBox()
            chips_flow.set_selection_mode(Gtk.SelectionMode.NONE)
            chips_flow.set_row_spacing(6)
            chips_flow.set_column_spacing(6)
            for fmt_name, fmt_val in _color_formats(col):
                btn = Gtk.Button(label=f"{fmt_name}  {fmt_val}")
                btn.add_css_class("v15-lib-secondary-btn")
                btn.set_tooltip_text(f"点击复制 {fmt_name}")
                btn.connect("clicked", lambda _b, v=fmt_val, n=fmt_name: self._copy_color_format(n, v))
                chips_flow.append(btn)
            self._body_box.append(chips_flow)
            return

        # 2. Image item: real picture + async full-resolution hydration
        if ident.family == ContentFamily.IMAGE or item.kind == "image":
            pic = Gtk.Picture()
            pic.set_content_fit(Gtk.ContentFit.CONTAIN)
            pic.set_can_shrink(True)
            pic.set_hexpand(True)
            pic.set_size_request(-1, 220)
            self._image_picture = pic

            cache = BoundedPreviewCache.shared()
            cache_key = f"clip:{item.id}"
            tex = cache.image(cache_key)
            if tex is None and item.thumbnail_data_url:
                tex = decode_data_url_texture(item.thumbnail_data_url)
            if tex is None and item.primary_file_path and os.path.isfile(item.primary_file_path):
                try:
                    tex = Gdk.Texture.new_from_filename(item.primary_file_path)
                    cache.store_image(cache_key, tex)
                except Exception:
                    tex = None
            if tex is not None:
                pic.set_paintable(tex)

            box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL)
            box.set_margin_top(10)
            box.set_margin_bottom(10)
            box.set_margin_start(10)
            box.set_margin_end(10)
            box.append(pic)
            self._body_box.append(_V15RoundedWell(box, bg=pal.preview_well_bg, border=pal.line, radius=12.0))

            # Fetch crisp original image bytes if not already cached in full
            full_key = f"clip-full:{item.id}"
            full_tex = cache.image(full_key)
            if full_tex is not None:
                pic.set_paintable(full_tex)
            elif item.kind == "image":
                item_id = item.id

                def _img_ok(res: tuple[bytes, str]) -> None:
                    if token != self._render_token or self._image_picture is not pic:
                        return
                    raw_bytes, _ctype = res
                    loaded = texture_from_bytes(raw_bytes)
                    if loaded is not None:
                        cache.store_image(full_key, loaded)
                        cache.store_image(cache_key, loaded)
                        pic.set_paintable(loaded)

                ClipboardStore.shared().api.fetch_item_content(item_id, on_success=_img_ok)
            return

        # 3. Code item: dark syntax-highlighted well
        if ident.family == ContentFamily.CODE:
            code_box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=8)
            code_box.set_margin_top(12)
            code_box.set_margin_bottom(12)
            code_box.set_margin_start(14)
            code_box.set_margin_end(14)

            lang_hdr = Gtk.Label(label=ident.display_name)
            lang_hdr.set_xalign(0.0)
            lang_hdr.set_markup(
                f'<span foreground="#8ca6d4" font_weight="600" size="9500">{GLib.markup_escape_text(ident.display_name)}</span>'
            )
            code_box.append(lang_hdr)

            full_code = (item.effective_text or item.preview or "")[:12000]
            code_lbl = Gtk.Label()
            code_lbl.set_xalign(0.0)
            code_lbl.set_yalign(0.0)
            code_lbl.set_hexpand(True)
            code_lbl.set_width_chars(1)
            code_lbl.set_max_width_chars(36)
            code_lbl.set_wrap(True)
            code_lbl.set_wrap_mode(Pango.WrapMode.WORD_CHAR)
            code_lbl.set_selectable(True)
            markup = highlight_code_pango_markup(full_code, ident.language or "", max_lines=120)
            code_lbl.set_markup(f'<span font_family="monospace" size="10500">{markup}</span>')
            code_box.append(code_lbl)

            self._body_box.append(_V15RoundedWell(code_box, bg=pal.code_well_bg, border=pal.line, radius=12.0))
            return

        # 4. Link item: clean URL well + open button
        if ident.family == ContentFamily.LINK:
            url = (item.effective_text or item.preview or "").strip()
            link_box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=10)
            link_box.set_margin_top(14)
            link_box.set_margin_bottom(14)
            link_box.set_margin_start(14)
            link_box.set_margin_end(14)

            url_lbl = Gtk.Label(label=url)
            url_lbl.add_css_class("v15-lib-inspector-body")
            url_lbl.set_xalign(0.0)
            url_lbl.set_hexpand(True)
            url_lbl.set_width_chars(1)
            url_lbl.set_max_width_chars(36)
            url_lbl.set_wrap(True)
            url_lbl.set_wrap_mode(Pango.WrapMode.CHAR)
            url_lbl.set_selectable(True)
            link_box.append(url_lbl)

            open_btn = Gtk.Button(label="在默认浏览器中打开")
            open_btn.add_css_class("v15-lib-secondary-btn")
            open_btn.set_halign(Gtk.Align.START)
            open_btn.connect("clicked", lambda _b, u=url: self._open_uri(u))
            link_box.append(open_btn)

            self._body_box.append(_V15RoundedWell(link_box, bg=pal.preview_well_bg, border=pal.line, radius=12.0))
            return

        # 5. Files / Documents / Media / Archive / Collection
        if item.files:
            files_box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=8)
            files_box.set_margin_top(12)
            files_box.set_margin_bottom(12)
            files_box.set_margin_start(12)
            files_box.set_margin_end(12)

            reg = V15ContentIdentityRegistry.shared()
            for fpath in item.files[:12]:
                f_ident = reg.identity_for_file_path(fpath, materialized=item.materialized)
                row = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=8)
                row.set_valign(Gtk.Align.CENTER)
                row.append(V15GlyphWidget(size=18.0, identity=f_ident, is_dark=self._is_dark))
                col = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=1)
                col.set_hexpand(True)
                name_lbl = Gtk.Label(label=os.path.basename(fpath) or fpath)
                name_lbl.add_css_class("v15-lib-row-title")
                name_lbl.set_xalign(0.0)
                name_lbl.set_ellipsize(Pango.EllipsizeMode.MIDDLE)
                path_lbl = Gtk.Label(label=os.path.dirname(fpath) or fpath)
                path_lbl.add_css_class("v15-lib-row-sub")
                path_lbl.set_xalign(0.0)
                path_lbl.set_ellipsize(Pango.EllipsizeMode.START)
                col.append(name_lbl)
                col.append(path_lbl)
                row.append(col)
                files_box.append(row)

            if len(item.files) > 12:
                more = Gtk.Label(label=f"其余 {len(item.files) - 12} 项文件…")
                more.add_css_class("v15-lib-muted")
                more.set_xalign(0.0)
                files_box.append(more)

            self._body_box.append(_V15RoundedWell(files_box, bg=pal.preview_well_bg, border=pal.line, radius=12.0))
            return

        # 6. Plain Text well
        body_text = (item.effective_text or item.preview or "").strip() or "（空文本）"
        txt_box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL)
        txt_box.set_margin_top(14)
        txt_box.set_margin_bottom(14)
        txt_box.set_margin_start(14)
        txt_box.set_margin_end(14)

        lbl = Gtk.Label(label=body_text[:16000])
        lbl.add_css_class("v15-lib-inspector-body")
        lbl.set_xalign(0.0)
        lbl.set_yalign(0.0)
        lbl.set_hexpand(True)
        lbl.set_width_chars(1)
        lbl.set_max_width_chars(36)
        lbl.set_wrap(True)
        lbl.set_wrap_mode(Pango.WrapMode.WORD_CHAR)
        lbl.set_selectable(True)
        txt_box.append(lbl)
        self._body_box.append(_V15RoundedWell(txt_box, bg=pal.preview_well_bg, border=pal.line, radius=12.0))

    def _append_metadata_grid(self, item: ClipboardItem, ident: ContentIdentity) -> None:
        grid = Gtk.Grid()
        grid.set_row_spacing(8)
        grid.set_column_spacing(18)
        grid.set_margin_top(4)

        rows: list[tuple[str, str]] = [
            ("类型", ident.display_name),
            ("大小", _format_inspector_size(item)),
            ("记录时间", _format_full_timestamp(item.created_at_ms or item.timestamp_ms)),
            ("出现次数", f"{max(1, int(item.seen_count))} 次"),
        ]
        if item.kind == "image" and item.width > 0 and item.height > 0:
            rows.insert(2, ("分辨率", f"{item.width} × {item.height} px"))

        for r_idx, (k_str, v_str) in enumerate(rows):
            k_lbl = Gtk.Label(label=k_str)
            k_lbl.add_css_class("v15-lib-muted")
            k_lbl.set_xalign(0.0)
            v_lbl = Gtk.Label(label=v_str)
            v_lbl.add_css_class("v15-lib-row-sub")
            v_lbl.set_xalign(0.0)
            v_lbl.set_hexpand(True)
            v_lbl.set_width_chars(1)
            v_lbl.set_ellipsize(Pango.EllipsizeMode.END)
            grid.attach(k_lbl, 0, r_idx, 1, 1)
            grid.attach(v_lbl, 1, r_idx, 1, 1)

        self._body_box.append(grid)

    def _copy_color_format(self, fmt_name: str, value: str) -> None:
        if self.on_copy_literal is not None:
            self.on_copy_literal(fmt_name, value)

    def _open_uri(self, uri: str) -> None:
        if not uri:
            return
        try:
            Gio.AppInfo.launch_default_for_uri(uri, None)
        except Exception:
            pass
