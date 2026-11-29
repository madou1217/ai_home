"""Pure GTK4/GSK optical materials for Paste Lumen V15.

Implements:
- Exact CSS linear-gradient angle geometry and GSK rounded-rect outset shadows.
- `V15OrbitBackdropWidget` (`.orbit` + `:before` + `:after` luminous glass shelf).
- `V15CardSurfaceWidget` (`.clip.v10card` gradient, shadows, pointer specular sheen,
  selected oblique `lightPass`, inner top glow, inner ring, and crisp 1px border).
- `V15ToastBannerWidget` (`.toast` floating notification with `"撤销"` action).
"""

from __future__ import annotations

import math
from typing import Callable, Optional

from gi.repository import Graphene, Gsk

from ..capabilities import GLib, Gtk
from .glyphs import V15GlyphWidget
from .tokens import (
    ColorRGBA,
    V15Color,
    V15Motion,
    V15ShadowSpec,
    V15Tokens,
    make_gsk_stop,
)


def css_gradient_points(degrees: float, width: float, height: float) -> tuple[Graphene.Point, Graphene.Point]:
    """Converts CSS `linear-gradient(<deg>deg, ...)` into exact pixel endpoints (+Y downward)."""
    rad = math.radians(degrees)
    dx = math.sin(rad)
    dy = -math.cos(rad)
    length = abs(width * dx) + abs(height * dy)
    cx = width * 0.5
    cy = height * 0.5
    half = length * 0.5
    return (
        Graphene.Point().init(cx - dx * half, cy - dy * half),
        Graphene.Point().init(cx + dx * half, cy + dy * half),
    )


def make_rounded_rect(x: float, y: float, w: float, h: float, radius: float) -> Gsk.RoundedRect:
    safe_w = max(0.0, float(w))
    safe_h = max(0.0, float(h))
    safe_r = max(0.0, min(float(radius), min(safe_w, safe_h) * 0.5))
    rr = Gsk.RoundedRect()
    rr.init_from_rect(Graphene.Rect().init(float(x), float(y), safe_w, safe_h), safe_r)
    return rr


def append_rounded_shadow(
    snapshot: Gtk.Snapshot,
    x: float,
    y: float,
    w: float,
    h: float,
    radius: float,
    spec: V15ShadowSpec,
    alpha_scale: float = 1.0,
) -> None:
    if w <= 0.5 or h <= 0.5 or alpha_scale <= 0.005:
        return
    rr = make_rounded_rect(x, y, w, h, radius)
    color = spec.color.scaled_alpha(alpha_scale).to_gdk()
    snapshot.append_outset_shadow(rr, color, spec.offset_x, spec.offset_y, spec.spread, spec.blur_radius)


def append_rounded_border(
    snapshot: Gtk.Snapshot,
    x: float,
    y: float,
    w: float,
    h: float,
    radius: float,
    width: float,
    color: ColorRGBA,
) -> None:
    if w <= 0.5 or h <= 0.5 or width <= 0.0 or color.a <= 0.004:
        return
    rr = make_rounded_rect(x, y, w, h, radius)
    gdk_c = color.to_gdk()
    snapshot.append_border(rr, [width, width, width, width], [gdk_c, gdk_c, gdk_c, gdk_c])


class V15OrbitBackdropWidget(Gtk.Widget):
    """Borderless luminous glass shelf backing each participating bottom display viewport.

    Renders:
    - Composited translucent backing + exact `.orbit` 3-stop light / 2-stop dark gradient
      (or static Reduce Transparency fill per §19.2).
    - `.orbit:before`: pointer-reactive top radial glow, secondary violet glow at (80%, 100%),
      and 100deg oblique glass sheen (light theme).
    - `inset 0 1px 0` top edge highlight.
    - `.orbit:after`: 2px top specular hairline with pointer spotlight and `0 0 14px 2px #c7e8ff60` halo.
    """

    def __init__(self) -> None:
        super().__init__()
        self._is_dark = V15Motion.is_dark_theme()
        self._glow_enabled = V15Motion.glow_enabled()
        self._pointer_ratio = 0.5
        self.set_hexpand(True)
        self.set_vexpand(True)
        self.set_can_target(False)

    def apply_appearance(self, is_dark: bool, glow_enabled: bool) -> None:
        self._is_dark = bool(is_dark)
        self._glow_enabled = bool(glow_enabled)
        self.queue_draw()

    def update_pointer_x(self, local_x: float) -> None:
        w = float(self.get_width())
        if w <= 1.0:
            return
        clamped = max(0.0, min(1.0, local_x / w))
        if abs(clamped - self._pointer_ratio) > 0.002:
            self._pointer_ratio = clamped
            if self._glow_enabled:
                self.queue_draw()

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 1.0 or h < 1.0:
            return

        rect = Graphene.Rect().init(0.0, 0.0, w, h)
        reduce_trans = V15Motion.is_reduce_transparency_active()
        shell = V15Tokens.Shell

        # 1. Base shelf surface
        p0, p1 = css_gradient_points(180.0, w, h)
        if reduce_trans:
            if self._is_dark:
                snapshot.append_linear_gradient(
                    rect,
                    p0,
                    p1,
                    [
                        make_gsk_stop(0.0, shell.DARK_REDUCE_TRANSPARENCY_TOP),
                        make_gsk_stop(1.0, shell.DARK_REDUCE_TRANSPARENCY_BOTTOM),
                    ],
                )
            else:
                snapshot.append_linear_gradient(
                    rect,
                    p0,
                    p1,
                    [
                        make_gsk_stop(0.0, shell.LIGHT_REDUCE_TRANSPARENCY_TOP),
                        make_gsk_stop(shell.LIGHT_GRADIENT_MID_LOC, shell.LIGHT_REDUCE_TRANSPARENCY_MID),
                        make_gsk_stop(1.0, shell.LIGHT_REDUCE_TRANSPARENCY_BOTTOM),
                    ],
                )
        else:
            # Subtle frosted translucent glass backing (honest Linux compositor alpha blend)
            if self._is_dark:
                snapshot.append_linear_gradient(
                    rect,
                    p0,
                    p1,
                    [
                        make_gsk_stop(0.0, shell.DARK_FROST_BACKING_TOP),
                        make_gsk_stop(1.0, shell.DARK_FROST_BACKING_BOTTOM),
                    ],
                )
                snapshot.append_linear_gradient(
                    rect,
                    p0,
                    p1,
                    [
                        make_gsk_stop(0.0, shell.DARK_GRADIENT_TOP),
                        make_gsk_stop(1.0, shell.DARK_GRADIENT_BOTTOM),
                    ],
                )
            else:
                snapshot.append_linear_gradient(
                    rect,
                    p0,
                    p1,
                    [
                        make_gsk_stop(0.0, shell.LIGHT_FROST_BACKING_TOP),
                        make_gsk_stop(1.0, shell.LIGHT_FROST_BACKING_BOTTOM),
                    ],
                )
                snapshot.append_linear_gradient(
                    rect,
                    p0,
                    p1,
                    [
                        make_gsk_stop(0.0, shell.LIGHT_GRADIENT_TOP),
                        make_gsk_stop(shell.LIGHT_GRADIENT_MID_LOC, shell.LIGHT_GRADIENT_MID),
                        make_gsk_stop(1.0, shell.LIGHT_GRADIENT_BOTTOM),
                    ],
                )

        # 2. `.orbit:before` ambient pointer glow, violet bottom glow, and 100deg oblique sheen
        glow_alpha = 1.0 if self._glow_enabled else 0.25
        mx = self._pointer_ratio * w

        ptr_color = (shell.DARK_POINTER_GLOW if self._is_dark else shell.LIGHT_POINTER_GLOW).scaled_alpha(glow_alpha)
        hradius = w * (0.35 if self._is_dark else 0.37)
        vradius = max(90.0, h * 0.62)
        snapshot.append_radial_gradient(
            rect,
            Graphene.Point().init(mx, 0.0),
            hradius,
            vradius,
            0.0,
            1.0,
            [
                make_gsk_stop(0.0, ptr_color),
                make_gsk_stop(0.45, ptr_color.scaled_alpha(0.36)),
                make_gsk_stop(1.0, ptr_color.with_alpha(0.0)),
            ],
        )

        sec_color = (shell.DARK_SECONDARY_GLOW if self._is_dark else shell.LIGHT_SECONDARY_GLOW).scaled_alpha(glow_alpha)
        snapshot.append_radial_gradient(
            rect,
            Graphene.Point().init(w * 0.80, h),
            w * 0.45,
            max(85.0, h * 0.60),
            0.0,
            1.0,
            [
                make_gsk_stop(0.0, sec_color),
                make_gsk_stop(0.45, sec_color.scaled_alpha(0.36)),
                make_gsk_stop(1.0, sec_color.with_alpha(0.0)),
            ],
        )

        if not self._is_dark and self._glow_enabled:
            op0, op1 = css_gradient_points(shell.LIGHT_OBLIQUE_SHEEN_DEGREES, w, h)
            snapshot.append_linear_gradient(
                rect,
                op0,
                op1,
                [
                    make_gsk_stop(0.0, ColorRGBA(1.0, 1.0, 1.0, 0.0)),
                    make_gsk_stop(shell.LIGHT_OBLIQUE_SHEEN_LOC, shell.LIGHT_OBLIQUE_SHEEN_PEAK),
                    make_gsk_stop(1.0, ColorRGBA(1.0, 1.0, 1.0, 0.0)),
                ],
            )

        # 3. `inset 0 1px 0` top line
        top_line = shell.DARK_TOP_INSET_LINE if self._is_dark else shell.LIGHT_TOP_INSET_LINE
        snapshot.append_color(top_line.to_gdk(), Graphene.Rect().init(0.0, 0.0, w, 1.0))

        # 4. `.orbit:after` 2px top specular hairline + soft halo glow
        rim_h = shell.TOP_SPECULAR_HEIGHT
        rim_rect = Graphene.Rect().init(0.0, 0.0, w, rim_h)
        if self._glow_enabled:
            # Soft downward halo from the top hairline (`0 0 14px 2px #c7e8ff60`)
            halo_rect = Graphene.Rect().init(0.0, 0.0, w, 16.0)
            snapshot.append_linear_gradient(
                halo_rect,
                Graphene.Point().init(0.0, 0.0),
                Graphene.Point().init(0.0, 16.0),
                [
                    make_gsk_stop(0.0, shell.TOP_SPECULAR_GLOW_COLOR),
                    make_gsk_stop(0.35, shell.TOP_SPECULAR_GLOW_COLOR.scaled_alpha(0.35)),
                    make_gsk_stop(1.0, shell.TOP_SPECULAR_GLOW_COLOR.with_alpha(0.0)),
                ],
            )

        rp0, rp1 = css_gradient_points(90.0, w, rim_h)
        snapshot.append_linear_gradient(
            rim_rect,
            rp0,
            rp1,
            [make_gsk_stop(loc, col.scaled_alpha(glow_alpha)) for loc, col in shell.TOP_SPECULAR_STOPS],
        )

        if self._glow_enabled:
            spot_rx = max(64.0, w * 0.42)
            snapshot.append_radial_gradient(
                rim_rect,
                Graphene.Point().init(mx, rim_h * 0.5),
                spot_rx,
                max(2.0, rim_h),
                0.0,
                1.0,
                [
                    make_gsk_stop(0.00, shell.TOP_SPECULAR_POINTER_PEAK),
                    make_gsk_stop(0.167, shell.TOP_SPECULAR_POINTER_MID),
                    make_gsk_stop(0.381, shell.TOP_SPECULAR_POINTER_OUTER),
                    make_gsk_stop(1.00, shell.TOP_SPECULAR_POINTER_OUTER.with_alpha(0.0)),
                ],
            )


class V15CardSurfaceWidget(Gtk.Widget):
    """Multi-layer V15 Orbit card glass surface hosting a single clipped content child.

    Rendering order matches `paste-lumen-v15.html` verbatim:
    1. Unclipped outer drop shadow & selected glow (`append_outset_shadow`).
    2. Rounded-clipped (`16px`) linear gradient (`155deg` light / `145deg` dark).
    3. Child widget subtree clipped cleanly to `16px` radius.
    4. Strictly above content:
       - `.clip:before` pointer-reactive radial specular sheen (opacity `0 -> 0.65`).
       - `.rail .clip.selected:after` top inset highlight (`inset 0 1px 7px`),
         oblique `122deg` `lightPass` (`850ms` keyframe -> `0.38` steady),
         and `1px` inner highlight ring.
       - Outer `1px` crisp border (`#ffffff95` / `#9fb8df4a`, selected `#f8fcff` / `#d4eaff`).
    """

    def __init__(self) -> None:
        super().__init__()
        self.set_layout_manager(Gtk.BinLayout())
        self.set_overflow(Gtk.Overflow.VISIBLE)

        self._child: Optional[Gtk.Widget] = None
        self._is_dark = False
        self._is_selected = False
        self._is_hovered = False
        self._glow_enabled = True
        self._shine_x = 0.5
        self._shine_y = 0.0

        # Smooth animated opacities for sheen & lightPass
        self._sheen_opacity = 0.0
        self._sheen_target = 0.0
        self._light_pass_opacity = 0.0
        self._light_pass_start_us = 0
        self._light_pass_animating = False
        self._tick_id = 0
        self._last_tick_us = 0

    def set_child(self, child: Optional[Gtk.Widget]) -> None:
        if self._child is child:
            return
        if self._child is not None:
            self._child.unparent()
        self._child = child
        if self._child is not None:
            self._child.set_parent(self)

    def get_child(self) -> Optional[Gtk.Widget]:
        return self._child

    def do_dispose(self) -> None:
        self._stop_tick()
        if self._child is not None:
            self._child.unparent()
            self._child = None
        Gtk.Widget.do_dispose(self)

    def apply_state(
        self,
        is_dark: bool,
        is_selected: bool,
        is_hovered: bool,
        glow_enabled: bool,
        animated: bool,
    ) -> None:
        was_selected = self._is_selected
        self._is_dark = bool(is_dark)
        self._is_selected = bool(is_selected)
        self._is_hovered = bool(is_hovered)
        self._glow_enabled = bool(glow_enabled)

        show_sheen = self._glow_enabled and (self._is_hovered or self._is_selected)
        self._sheen_target = V15Tokens.Card.SPECULAR_SHEEN_ACTIVE_OPACITY if show_sheen else 0.0

        use_anim = animated and V15Motion.is_enabled()
        if not use_anim:
            self._sheen_opacity = self._sheen_target
            self._light_pass_animating = False
            self._light_pass_opacity = (
                V15Tokens.Card.SELECTED_LIGHT_PASS_STEADY_OPACITY
                if (self._glow_enabled and self._is_selected)
                else 0.0
            )
            self._stop_tick()
            self.queue_draw()
            return

        if self._is_selected and not was_selected and self._glow_enabled:
            self._light_pass_start_us = GLib.get_monotonic_time()
            self._light_pass_animating = True
            self._light_pass_opacity = 0.0
        elif not self._is_selected or not self._glow_enabled:
            self._light_pass_animating = False
            self._light_pass_opacity = 0.0

        self._ensure_tick()
        self.queue_draw()

    def update_specular_point(self, local_x: float, local_y: float) -> None:
        w = float(self.get_width())
        h = float(self.get_height())
        if w <= 1.0 or h <= 1.0:
            return
        nx = max(0.0, min(1.0, local_x / w))
        ny = max(0.0, min(1.0, local_y / h))
        if abs(nx - self._shine_x) > 0.005 or abs(ny - self._shine_y) > 0.005:
            self._shine_x = nx
            self._shine_y = ny
            if self._sheen_opacity > 0.005:
                self.queue_draw()

    def _ensure_tick(self) -> None:
        if self._tick_id:
            return
        self._last_tick_us = GLib.get_monotonic_time()
        if self.get_mapped():
            self._tick_id = self.add_tick_callback(self._on_tick)
        else:
            self._sheen_opacity = self._sheen_target
            self._light_pass_animating = False
            self._light_pass_opacity = (
                V15Tokens.Card.SELECTED_LIGHT_PASS_STEADY_OPACITY
                if (self._glow_enabled and self._is_selected)
                else 0.0
            )

    def _stop_tick(self) -> None:
        if self._tick_id:
            try:
                self.remove_tick_callback(self._tick_id)
            except Exception:
                pass
            self._tick_id = 0

    def do_unmap(self) -> None:
        self._stop_tick()
        Gtk.Widget.do_unmap(self)

    def _on_tick(self, _widget: Gtk.Widget, _clock: object) -> bool:
        now = GLib.get_monotonic_time()
        dt = max(0.001, min(0.05, (now - self._last_tick_us) / 1_000_000.0))
        self._last_tick_us = now

        still_active = False

        # Smooth sheen opacity (~250ms transition)
        diff = self._sheen_target - self._sheen_opacity
        if abs(diff) > 0.004:
            step = min(abs(diff), dt / 0.25 * V15Tokens.Card.SPECULAR_SHEEN_ACTIVE_OPACITY)
            self._sheen_opacity += step if diff > 0 else -step
            still_active = True
        else:
            self._sheen_opacity = self._sheen_target

        # `@keyframes lightPass .85s ease-out both` (0 -> 1.0 @ 40% -> 0.38)
        if self._light_pass_animating:
            elapsed = (now - self._light_pass_start_us) / 1_000_000.0
            dur = V15Tokens.Card.SELECTED_LIGHT_PASS_DURATION
            t = max(0.0, min(1.0, elapsed / dur))
            steady = V15Tokens.Card.SELECTED_LIGHT_PASS_STEADY_OPACITY
            if t < 0.40:
                u = t / 0.40
                eased = 1.0 - (1.0 - u) * (1.0 - u)
                self._light_pass_opacity = eased
            else:
                u = (t - 0.40) / 0.60
                eased = 1.0 - (1.0 - u) * (1.0 - u)
                self._light_pass_opacity = 1.0 + (steady - 1.0) * eased
            if t >= 1.0:
                self._light_pass_opacity = steady
                self._light_pass_animating = False
            else:
                still_active = True

        self.queue_draw()
        if not still_active:
            self._tick_id = 0
            return False
        return True

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 2.0 or h < 2.0:
            return

        card = V15Tokens.Card
        r = card.CORNER_RADIUS

        # 1. Outer drop shadow + selected optical halo (unclipped)
        if self._is_selected:
            shadow = card.DARK_SELECTED_SHADOW if self._is_dark else card.LIGHT_SELECTED_SHADOW
            append_rounded_shadow(snapshot, 0.0, 0.0, w, h, r, shadow)
            if self._glow_enabled:
                glow = card.DARK_SELECTED_GLOW if self._is_dark else card.LIGHT_SELECTED_GLOW
                append_rounded_shadow(snapshot, 0.0, 0.0, w, h, r, glow)
        else:
            shadow = card.DARK_SHADOW if self._is_dark else card.LIGHT_SHADOW
            append_rounded_shadow(snapshot, 0.0, 0.0, w, h, r, shadow)

        # 2. Clipped card body & children
        rr = make_rounded_rect(0.0, 0.0, w, h, r)
        rect = Graphene.Rect().init(0.0, 0.0, w, h)
        snapshot.push_rounded_clip(rr)

        if self._is_dark:
            p0, p1 = css_gradient_points(card.DARK_GRADIENT_DEGREES, w, h)
            stops = [
                make_gsk_stop(0.0, card.DARK_GRADIENT_START),
                make_gsk_stop(1.0, card.DARK_GRADIENT_END),
            ]
        else:
            p0, p1 = css_gradient_points(card.LIGHT_GRADIENT_DEGREES, w, h)
            stops = [
                make_gsk_stop(0.0, card.LIGHT_GRADIENT_START),
                make_gsk_stop(1.0, card.LIGHT_GRADIENT_END),
            ]
        snapshot.append_linear_gradient(rect, p0, p1, stops)

        if self._child is not None:
            self.snapshot_child(self._child, snapshot)

        # 3. Optical overlay strictly above content
        if self._glow_enabled and self._sheen_opacity > 0.004:
            sheen_base = card.DARK_SPECULAR_SHEEN if self._is_dark else card.LIGHT_SPECULAR_SHEEN
            sheen_c = sheen_base.scaled_alpha(self._sheen_opacity)
            rad = max(w, h) * 0.46
            snapshot.append_radial_gradient(
                rect,
                Graphene.Point().init(self._shine_x * w, self._shine_y * h),
                rad,
                rad,
                0.0,
                1.0,
                [
                    make_gsk_stop(0.0, sheen_c),
                    make_gsk_stop(0.45, sheen_c.scaled_alpha(0.36)),
                    make_gsk_stop(1.0, sheen_c.with_alpha(0.0)),
                ],
            )

        if self._glow_enabled and self._is_selected:
            # Top inset specular highlight (`inset 0 1px 7px #fff9` / `#c7e0ff4a`)
            top_h = card.SELECTED_INNER_HIGHLIGHT_HEIGHT
            top_c = card.DARK_SELECTED_INNER_HIGHLIGHT if self._is_dark else card.LIGHT_SELECTED_INNER_HIGHLIGHT
            snapshot.append_linear_gradient(
                Graphene.Rect().init(0.0, 0.0, w, top_h),
                Graphene.Point().init(0.0, 0.0),
                Graphene.Point().init(0.0, top_h),
                [
                    make_gsk_stop(0.0, top_c.scaled_alpha(0.90)),
                    make_gsk_stop(0.40, top_c.scaled_alpha(0.38)),
                    make_gsk_stop(1.0, top_c.with_alpha(0.0)),
                ],
            )

            # Oblique 122deg lightPass
            if self._light_pass_opacity > 0.004:
                lp0, lp1 = css_gradient_points(card.SELECTED_LIGHT_PASS_DEGREES, w, h)
                peak = card.SELECTED_LIGHT_PASS_PEAK.scaled_alpha(self._light_pass_opacity)
                snapshot.append_linear_gradient(
                    rect,
                    lp0,
                    lp1,
                    [
                        make_gsk_stop(0.10, peak.with_alpha(0.0)),
                        make_gsk_stop(0.30, peak),
                        make_gsk_stop(0.48, peak.with_alpha(0.0)),
                    ],
                )

            # 1px inner ring (`inset 0 0 0 1px #fff` / `#bcd9ff`)
            inner_ring = (card.DARK_SELECTED_INNER_RING if self._is_dark else card.LIGHT_SELECTED_INNER_RING).scaled_alpha(0.95)
            append_rounded_border(snapshot, 1.0, 1.0, w - 2.0, h - 2.0, max(0.0, r - 1.0), 1.0, inner_ring)

        snapshot.pop()  # end rounded clip

        # 4. Crisp 1px outer border
        if self._is_selected:
            border_c = card.DARK_SELECTED_BORDER_COLOR if self._is_dark else card.LIGHT_SELECTED_BORDER_COLOR
        else:
            border_c = card.DARK_BORDER_COLOR if self._is_dark else card.LIGHT_BORDER_COLOR
        append_rounded_border(snapshot, 0.0, 0.0, w, h, r, card.BORDER_WIDTH, border_c)


class V15ToastBannerWidget(Gtk.Widget):
    """Temporary floating toast pill above Orbit viewport (`.toast`)."""

    def __init__(self, on_undo: Optional[Callable[[], None]] = None) -> None:
        super().__init__()
        self.set_layout_manager(Gtk.BinLayout())
        self.set_halign(Gtk.Align.CENTER)
        self.set_valign(Gtk.Align.START)
        self.set_margin_top(10)
        self.set_visible(False)
        self.set_opacity(0.0)
        self.set_overflow(Gtk.Overflow.VISIBLE)

        self.on_undo = on_undo
        self._hide_timer_id = 0
        self._fade_tick_id = 0
        self._fade_start_us = 0
        self._fade_from = 0.0
        self._fade_to = 0.0
        self._fade_dur = 0.25
        self._fade_on_done: Optional[Callable[[], None]] = None

        row = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=int(V15Tokens.Toast.GAP))
        row.set_margin_top(int(V15Tokens.Toast.PADDING_VERTICAL))
        row.set_margin_bottom(int(V15Tokens.Toast.PADDING_VERTICAL))
        row.set_margin_start(int(V15Tokens.Toast.PADDING_HORIZONTAL))
        row.set_margin_end(int(V15Tokens.Toast.PADDING_HORIZONTAL))
        row.set_valign(Gtk.Align.CENTER)

        self._icon = V15GlyphWidget(
            size=15.0,
            action_name="check",
            color=V15Tokens.Toast.TEXT_COLOR,
            stroke_width=1.8,
        )
        self._label = Gtk.Label(label="")
        self._label.set_ellipsize(3)  # Pango.EllipsizeMode.END
        self._label.set_max_width_chars(44)
        self._label.set_markup("")

        self._undo_btn = Gtk.Button(label="撤销")
        self._undo_btn.add_css_class("v15-toast-btn")
        self._undo_btn.set_has_frame(False)
        self._undo_btn.set_visible(False)
        self._undo_btn.connect("clicked", self._on_undo_clicked)

        row.append(self._icon)
        row.append(self._label)
        row.append(self._undo_btn)
        self._content_box = row
        self._content_box.set_parent(self)

    def do_dispose(self) -> None:
        self._cancel_timers()
        if self._content_box is not None:
            self._content_box.unparent()
            self._content_box = None  # type: ignore[assignment]
        Gtk.Widget.do_dispose(self)

    def _cancel_timers(self) -> None:
        if self._hide_timer_id:
            GLib.source_remove(self._hide_timer_id)
            self._hide_timer_id = 0
        if self._fade_tick_id:
            try:
                self.remove_tick_callback(self._fade_tick_id)
            except Exception:
                pass
            self._fade_tick_id = 0

    def show_message(self, message: str, show_undo: bool = False) -> None:
        self._cancel_timers()
        escaped = GLib.markup_escape_text(message)
        self._label.set_markup(
            f'<span foreground="#ffffff" font_weight="500" size="{int(V15Tokens.Toast.FONT_SIZE * 1024)}">{escaped}</span>'
        )
        self._undo_btn.set_visible(bool(show_undo))
        self.set_visible(True)

        if V15Motion.is_enabled() and self.get_mapped():
            self._animate_opacity(float(self.get_opacity()), 1.0, 0.25)
        else:
            self.set_opacity(1.0)

        delay_ms = int(round(V15Tokens.Toast.AUTO_DISMISS_DELAY * 1000))
        self._hide_timer_id = GLib.timeout_add(delay_ms, self._on_auto_dismiss)

    def _on_auto_dismiss(self) -> bool:
        self._hide_timer_id = 0
        self.dismiss(immediate=False)
        return False

    def dismiss(self, immediate: bool = False) -> None:
        self._cancel_timers()
        if not self.get_visible():
            return
        if immediate or not V15Motion.is_enabled() or not self.get_mapped():
            self.set_opacity(0.0)
            self.set_visible(False)
            return

        def _done() -> None:
            if self.get_opacity() <= 0.02:
                self.set_visible(False)

        self._animate_opacity(float(self.get_opacity()), 0.0, 0.22, on_done=_done)

    def _animate_opacity(
        self,
        start: float,
        end: float,
        duration: float,
        on_done: Optional[Callable[[], None]] = None,
    ) -> None:
        if self._fade_tick_id:
            try:
                self.remove_tick_callback(self._fade_tick_id)
            except Exception:
                pass
            self._fade_tick_id = 0
        self._fade_from = start
        self._fade_to = end
        self._fade_dur = max(0.01, duration)
        self._fade_start_us = GLib.get_monotonic_time()
        self._fade_on_done = on_done
        self._fade_tick_id = self.add_tick_callback(self._on_fade_tick)

    def _on_fade_tick(self, _widget: Gtk.Widget, _clock: object) -> bool:
        elapsed = (GLib.get_monotonic_time() - self._fade_start_us) / 1_000_000.0
        t = max(0.0, min(1.0, elapsed / self._fade_dur))
        eased = 1.0 - (1.0 - t) * (1.0 - t)
        self.set_opacity(self._fade_from + (self._fade_to - self._fade_from) * eased)
        if t >= 1.0:
            self._fade_tick_id = 0
            cb = self._fade_on_done
            self._fade_on_done = None
            if cb is not None:
                cb()
            return False
        return True

    def _on_undo_clicked(self, _btn: Gtk.Button) -> None:
        self.dismiss(immediate=True)
        if self.on_undo is not None:
            self.on_undo()

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 2.0 or h < 2.0:
            return
        t = V15Tokens.Toast
        append_rounded_shadow(snapshot, 0.0, 0.0, w, h, t.CORNER_RADIUS, t.SHADOW)
        rr = make_rounded_rect(0.0, 0.0, w, h, t.CORNER_RADIUS)
        snapshot.push_rounded_clip(rr)
        snapshot.append_color(t.BACKGROUND.to_gdk(), Graphene.Rect().init(0.0, 0.0, w, h))
        if self._content_box is not None:
            self.snapshot_child(self._content_box, snapshot)
        snapshot.pop()
        append_rounded_border(snapshot, 0.0, 0.0, w, h, t.CORNER_RADIUS, 1.0, t.BORDER_COLOR)
