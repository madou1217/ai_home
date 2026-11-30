"""V15 Optical Dots 3.0 vertical 5-point sliding navigator and non-interactive hover bubble.

Implements README-Lumen-V15.md §3.2, §16.1, A05/A06/A20/A22/A23:
- 38 DIP column width, 26 DIP step, 5 visible slots (130 DIP window), fixed 10 categories.
- Strictly non-wrapping head/tail clamp.
- Pure 5×5 optical dots: zero halo rings, zero ripple waves, zero spine lines.
- Hover wakes dots & plays directional neighbor scale/opacity stagger without auto-filtering.
- Dormant low-brightness return 900ms after leaving hotzone / finishing input.
- Floating non-interactive category bubble (`left: 37px`, pointer-events none) aligned with
  the hovered/active dot without blocking card interaction or requiring X11 window coords.
"""

from __future__ import annotations

import math
from dataclasses import dataclass
from typing import Callable, Optional

from gi.repository import Graphene, Gsk, Pango

from ..capabilities import Gdk, GLib, Gtk
from .identity import ALL_LOGICAL_CATEGORIES, LogicalCategory
from .materials import append_rounded_border, append_rounded_shadow, make_rounded_rect
from .tokens import ColorRGBA, V15Motion, V15Tokens


@dataclass
class _DotAnimState:
    scale: float = V15Tokens.Dots.IDLE_SCALE
    opacity: float = V15Tokens.Dots.IDLE_OPACITY
    scale_from: float = V15Tokens.Dots.IDLE_SCALE
    scale_to: float = V15Tokens.Dots.IDLE_SCALE
    scale_start_us: int = 0
    scale_dur_us: int = 0
    opacity_from: float = V15Tokens.Dots.IDLE_OPACITY
    opacity_to: float = V15Tokens.Dots.IDLE_OPACITY
    opacity_start_us: int = 0
    opacity_dur_us: int = 0
    # Optional keyframe stagger pulse (sweep / category switch / cross-category capture)
    pulse_active: bool = False
    pulse_start_us: int = 0
    pulse_dur_us: int = 0
    pulse_from_scale: float = 1.0
    pulse_peak_scale: float = 1.8
    pulse_peak_opacity: float = 1.0


class V15OpticalDotBubbleWidget(Gtk.Widget):
    """Non-interactive floating category bubble anchored next to the 38 DIP dots column.

    Positioned inside the leftmost Orbit viewport overlay (`can_target = False`) so it works
    identically on Wayland layer-shell, X11, and Xvfb without grabbing input focus.
    """

    def __init__(self) -> None:
        super().__init__()
        self.set_can_target(False)
        self.set_focusable(False)
        self.set_hexpand(True)
        self.set_vexpand(True)

        self._text = ""
        self._is_dark = False
        self._visible_target = False
        self._opacity = 0.0
        self._opacity_from = 0.0
        self._opacity_start_us = 0

        self._slot_y = 0.0
        self._slot_y_from = 0.0
        self._slot_y_to = 0.0
        self._slide_x = -5.0
        self._slide_x_from = -5.0
        self._slide_x_to = -5.0
        self._pos_start_us = 0

        self._tick_id = 0

    def apply_appearance(self, is_dark: bool) -> None:
        self._is_dark = bool(is_dark)
        self.queue_draw()

    def show_bubble(self, text: str, target_y: float) -> None:
        now = GLib.get_monotonic_time()
        was_visible = self._visible_target and self._opacity > 0.05
        self._text = text
        self._visible_target = True

        if not V15Motion.is_enabled() or not self.get_mapped():
            self._opacity = 1.0
            self._opacity_from = 1.0
            self._slot_y = target_y
            self._slot_y_from = target_y
            self._slot_y_to = target_y
            self._slide_x = 0.0
            self._slide_x_from = 0.0
            self._slide_x_to = 0.0
            self._stop_tick()
            self.queue_draw()
            return

        self._opacity_from = self._opacity
        self._opacity_start_us = now
        self._slot_y_from = self._slot_y if was_visible else target_y
        self._slot_y_to = target_y
        self._slide_x_from = self._slide_x if was_visible else -5.0
        self._slide_x_to = 0.0
        self._pos_start_us = now
        self._ensure_tick()
        self.queue_draw()

    def hide_bubble(self, immediate: bool = False) -> None:
        if not self._visible_target and self._opacity <= 0.004:
            return
        self._visible_target = False
        if immediate or not V15Motion.is_enabled() or not self.get_mapped():
            self._opacity = 0.0
            self._slide_x = -5.0
            self._stop_tick()
            self.queue_draw()
            return
        now = GLib.get_monotonic_time()
        self._opacity_from = self._opacity
        self._opacity_start_us = now
        self._slide_x_from = self._slide_x
        self._slide_x_to = -5.0
        self._slot_y_from = self._slot_y
        self._slot_y_to = self._slot_y
        self._pos_start_us = now
        self._ensure_tick()
        self.queue_draw()

    def _ensure_tick(self) -> None:
        if self._tick_id or not self.get_mapped():
            return
        self._tick_id = self.add_tick_callback(self._on_tick)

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
        dots = V15Tokens.Dots
        still = False

        # Opacity transition (250ms)
        op_dur = max(1.0, dots.BUBBLE_OPACITY_DURATION * 1_000_000.0)
        op_t = max(0.0, min(1.0, (now - self._opacity_start_us) / op_dur))
        target_op = 1.0 if self._visible_target else 0.0
        self._opacity = self._opacity_from + (target_op - self._opacity_from) * op_t
        if op_t < 1.0:
            still = True

        # Transform transition (400ms cubic-bezier(.18,.86,.22,1))
        pos_dur = max(1.0, dots.BUBBLE_TRANSFORM_DURATION * 1_000_000.0)
        pos_t = max(0.0, min(1.0, (now - self._pos_start_us) / pos_dur))
        eased = dots.BUBBLE_TRANSFORM_CURVE.evaluate(pos_t)
        self._slot_y = self._slot_y_from + (self._slot_y_to - self._slot_y_from) * eased
        self._slide_x = self._slide_x_from + (self._slide_x_to - self._slide_x_from) * eased
        if pos_t < 1.0:
            still = True

        self.queue_draw()
        if not still:
            self._tick_id = 0
            return False
        return True

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        if self._opacity <= 0.005 or not self._text:
            return
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 10.0 or h < 10.0:
            return

        dots = V15Tokens.Dots
        layout = Pango.Layout.new(self.get_pango_context())
        desc = Pango.FontDescription.from_string(f"Sans Medium {dots.BUBBLE_FONT_SIZE:.1f}px")
        layout.set_font_description(desc)
        layout.set_text(self._text, -1)
        _, logical = layout.get_pixel_extents()

        pill_w = float(logical.width) + dots.BUBBLE_PAD_H * 2.0
        pill_h = float(logical.height) + dots.BUBBLE_PAD_V * 2.0
        x = dots.BUBBLE_LEFT_OFFSET + self._slide_x
        y = max(6.0, min(h - pill_h - 6.0, self._slot_y))

        snapshot.push_opacity(self._opacity)
        append_rounded_shadow(snapshot, x, y, pill_w, pill_h, dots.BUBBLE_CORNER_RADIUS, dots.BUBBLE_SHADOW)
        rr = make_rounded_rect(x, y, pill_w, pill_h, dots.BUBBLE_CORNER_RADIUS)
        snapshot.push_rounded_clip(rr)
        bg = dots.BUBBLE_DARK_BG if self._is_dark else dots.BUBBLE_LIGHT_BG
        snapshot.append_color(bg.to_gdk(), Graphene.Rect().init(x, y, pill_w, pill_h))
        snapshot.pop()

        if self._is_dark:
            append_rounded_border(snapshot, x, y, pill_w, pill_h, dots.BUBBLE_CORNER_RADIUS, 1.0, dots.BUBBLE_DARK_BORDER)

        fg = dots.BUBBLE_DARK_TEXT if self._is_dark else dots.BUBBLE_LIGHT_TEXT
        tx = x + dots.BUBBLE_PAD_H - float(logical.x)
        ty = y + (pill_h - float(logical.height)) * 0.5 - float(logical.y)
        snapshot.save()
        snapshot.translate(Graphene.Point().init(tx, ty))
        snapshot.append_layout(layout, fg.to_gdk())
        snapshot.restore()
        snapshot.pop()


class V15OpticalDotsWidget(Gtk.Widget):
    """Strict V15 Optical Dots 3.0 vertical 5-point sliding navigator (`38` DIP column)."""

    def __init__(
        self,
        bubble: Optional[V15OpticalDotBubbleWidget] = None,
        on_select_category: Optional[Callable[[LogicalCategory], None]] = None,
    ) -> None:
        super().__init__()
        self.set_size_request(int(V15Tokens.Dots.COLUMN_WIDTH), -1)
        self.set_vexpand(True)
        self.set_hexpand(False)
        self.set_overflow(Gtk.Overflow.HIDDEN)
        self.set_accessible_role(Gtk.AccessibleRole.GROUP)
        self.update_property([Gtk.AccessibleProperty.LABEL], ["剪贴板类型切换"])

        self._categories = ALL_LOGICAL_CATEGORIES
        self._bubble = bubble
        self.on_select_category = on_select_category

        self._active_category: LogicalCategory = LogicalCategory.ALL
        self._counts: dict[LogicalCategory, int] = {cat: 0 for cat in self._categories}
        self._is_dark = V15Motion.is_dark_theme()
        self._glow_enabled = V15Motion.glow_enabled()

        self._is_pointer_inside = False
        self._is_feedback_awake = False
        self._hovered_index: Optional[int] = None
        self._pressed_index: Optional[int] = None
        self._keyboard_focused_index: Optional[int] = None
        self._sleep_timer_id = 0

        # Track sliding offset (in pixels, negative)
        self._track_offset_y = 0.0
        self._track_from_y = 0.0
        self._track_to_y = 0.0
        self._track_start_us = 0
        self._track_dur_us = 0

        self._dot_states: list[_DotAnimState] = [_DotAnimState() for _ in self._categories]
        self._tick_id = 0

        # Wheel accumulator (42px threshold, 180ms reset)
        self._wheel_accum = 0.0
        self._last_wheel_us = 0

        self._install_controllers()
        self._refresh_targets(animated=False)

    @property
    def active_category(self) -> LogicalCategory:
        return self._active_category

    @property
    def has_keyboard_focus(self) -> bool:
        return self._keyboard_focused_index is not None

    @property
    def _is_awake(self) -> bool:
        return self._is_pointer_inside or self._is_feedback_awake or (self._keyboard_focused_index is not None)

    def _install_controllers(self) -> None:
        motion = Gtk.EventControllerMotion.new()
        motion.connect("enter", self._on_pointer_enter)
        motion.connect("motion", self._on_pointer_motion)
        motion.connect("leave", self._on_pointer_leave)
        self.add_controller(motion)

        click = Gtk.GestureClick.new()
        click.set_button(1)
        click.connect("pressed", self._on_pressed)
        click.connect("released", self._on_released)
        click.connect("stopped", self._on_press_cancelled)
        self.add_controller(click)

        scroll = Gtk.EventControllerScroll.new(
            Gtk.EventControllerScrollFlags.BOTH_AXES
        )
        scroll.connect("scroll", self._on_scroll)
        self.add_controller(scroll)

    def do_dispose(self) -> None:
        self._cancel_sleep_timer()
        self._stop_tick()
        Gtk.Widget.do_dispose(self)

    def do_unmap(self) -> None:
        self._stop_tick()
        Gtk.Widget.do_unmap(self)

    # ------------------------------------------------------------------
    # Public State API
    # ------------------------------------------------------------------

    def apply_appearance(self, is_dark: bool, glow_enabled: bool) -> None:
        self._is_dark = bool(is_dark)
        self._glow_enabled = bool(glow_enabled)
        if self._bubble is not None:
            self._bubble.apply_appearance(is_dark)
        self.queue_draw()

    def update_state(
        self,
        active: LogicalCategory,
        counts: dict[LogicalCategory, int],
        animated: bool = True,
    ) -> None:
        prev_idx = self._category_index(self._active_category)
        next_idx = self._category_index(active)
        changed = active != self._active_category

        self._active_category = active
        self._counts = dict(counts)

        if self._keyboard_focused_index is not None:
            start = self._window_start(next_idx)
            if not (start <= self._keyboard_focused_index < start + V15Tokens.Dots.VISIBLE_COUNT):
                self._keyboard_focused_index = next_idx

        if changed:
            self._trigger_feedback_wake(next_idx)
        elif self._is_awake:
            bubble_idx = self._hovered_index if self._hovered_index is not None else (
                self._keyboard_focused_index if self._keyboard_focused_index is not None else next_idx
            )
            self._show_bubble(bubble_idx)

        self._refresh_targets(animated=animated)

        if changed and animated and V15Motion.is_enabled():
            self._play_switch_stagger(next_idx)

    def step_category(self, delta: int) -> None:
        cur = self._category_index(self._active_category)
        nxt = max(0, min(len(self._categories) - 1, cur + delta))
        if nxt == cur:
            self._trigger_feedback_wake(cur)
            self._refresh_targets(animated=True)
            if V15Motion.is_enabled():
                self._play_switch_stagger(cur)
            return
        if self.on_select_category is not None:
            self.on_select_category(self._categories[nxt])

    def handle_type_wheel(self, dx: float, dy: float, unit: Optional[object] = None) -> bool:
        raw = dy if abs(dy) >= abs(dx) else dx
        if abs(raw) < 1e-4:
            return True
        # GTK4 scroll deltas: wheel clicks are ~1.0 (discrete) whereas touchpads are pixel-scaled
        if unit is not None and hasattr(Gdk, "ScrollUnit") and unit == Gdk.ScrollUnit.SURFACE:
            normalized = raw
        else:
            normalized = raw * 22.0 if abs(raw) <= 3.0 else raw
        normalized = max(-240.0, min(240.0, normalized))

        now = GLib.get_monotonic_time()
        same_dir = (self._wheel_accum == 0.0) or ((normalized > 0) == (self._wheel_accum > 0))
        reset_us = int(V15Tokens.Dots.WHEEL_RESET_INTERVAL * 1_000_000)
        if (now - self._last_wheel_us) > reset_us or not same_dir:
            self._wheel_accum = 0.0
        self._last_wheel_us = now
        self._wheel_accum += normalized

        if abs(self._wheel_accum) >= V15Tokens.Dots.WHEEL_ACCUMULATOR_THRESHOLD:
            step = 1 if self._wheel_accum > 0 else -1
            self._wheel_accum = 0.0
            self.step_category(step)
        return True

    def pulse_category_dot(self, category: LogicalCategory) -> None:
        if not V15Motion.is_enabled():
            return
        idx = self._category_index(category)
        start = self._window_start(self._category_index(self._active_category))
        if not (start <= idx < start + V15Tokens.Dots.VISIBLE_COUNT):
            return
        self._start_dot_pulse(idx, from_scale=1.0, peak_scale=1.9, peak_opacity=1.0, duration_s=0.30, delay_s=0.0)
        self._ensure_tick()

    # ------------------------------------------------------------------
    # Keyboard Focus Navigation (§3.3)
    # ------------------------------------------------------------------

    def focus_active_dot(self) -> None:
        idx = self._category_index(self._active_category)
        self._keyboard_focused_index = idx
        self._cancel_sleep_timer()
        self._refresh_targets(animated=True)
        self._show_bubble(idx)

    def move_keyboard_focus(self, delta: int) -> None:
        active_idx = self._category_index(self._active_category)
        start = self._window_start(active_idx)
        end = start + V15Tokens.Dots.VISIBLE_COUNT - 1
        cur = self._keyboard_focused_index if self._keyboard_focused_index is not None else active_idx
        nxt = max(start, min(end, cur + delta))
        self._keyboard_focused_index = nxt
        self._refresh_targets(animated=True)
        self._show_bubble(nxt)

    def activate_focused_dot(self) -> bool:
        idx = self._keyboard_focused_index
        if idx is None or not (0 <= idx < len(self._categories)):
            return False
        cat = self._categories[idx]
        if cat == self._active_category:
            self._trigger_feedback_wake(idx)
            self._refresh_targets(animated=True)
        elif self.on_select_category is not None:
            self.on_select_category(cat)
        return True

    def clear_keyboard_focus(self) -> None:
        if self._keyboard_focused_index is None:
            return
        self._keyboard_focused_index = None
        self._schedule_sleep_if_dormant()
        self._refresh_targets(animated=True)

    def reset_transient_state(self) -> None:
        self._cancel_sleep_timer()
        self._is_pointer_inside = False
        self._is_feedback_awake = False
        self._hovered_index = None
        self._pressed_index = None
        self._keyboard_focused_index = None
        self._wheel_accum = 0.0
        if self._bubble is not None:
            self._bubble.hide_bubble(immediate=True)
        self._refresh_targets(animated=False)

    # ------------------------------------------------------------------
    # Input Handlers
    # ------------------------------------------------------------------

    def _window_top_y(self) -> float:
        h = float(self.get_height())
        return max(0.0, math.floor((h - V15Tokens.Dots.WINDOW_HEIGHT) * 0.5))

    def _hit_visible_index(self, local_y: float) -> Optional[int]:
        win_y = self._window_top_y()
        rel_y = local_y - win_y
        if rel_y < 0.0 or rel_y >= V15Tokens.Dots.WINDOW_HEIGHT:
            return None
        slot = int(rel_y // V15Tokens.Dots.STEP_HEIGHT)
        start = self._window_start(self._category_index(self._active_category))
        idx = start + slot
        if start <= idx < start + V15Tokens.Dots.VISIBLE_COUNT and 0 <= idx < len(self._categories):
            return idx
        return None

    def _on_pointer_enter(self, _ctrl: Gtk.EventControllerMotion, _x: float, y: float) -> None:
        self._is_pointer_inside = True
        self._cancel_sleep_timer()
        hit = self._hit_visible_index(y)
        if hit is not None:
            self._handle_hover_index(hit)
        else:
            self._refresh_targets(animated=True)
            self._show_bubble(self._category_index(self._active_category))

    def _on_pointer_motion(self, _ctrl: Gtk.EventControllerMotion, _x: float, y: float) -> None:
        self._is_pointer_inside = True
        hit = self._hit_visible_index(y)
        if hit is not None and hit != self._hovered_index:
            self._handle_hover_index(hit)

    def _on_pointer_leave(self, _ctrl: Gtk.EventControllerMotion) -> None:
        self._is_pointer_inside = False
        self._hovered_index = None
        self._pressed_index = None
        self._schedule_sleep_if_dormant()
        self._refresh_targets(animated=True)

    def _on_pressed(self, gesture: Gtk.GestureClick, _n: int, _x: float, y: float) -> None:
        hit = self._hit_visible_index(y)
        if hit is None:
            return
        gesture.set_state(Gtk.EventSequenceState.CLAIMED)
        self._pressed_index = hit
        self._refresh_targets(animated=True)

    def _on_released(self, _gesture: Gtk.GestureClick, _n: int, _x: float, y: float) -> None:
        was_pressed = self._pressed_index
        self._pressed_index = None
        self._refresh_targets(animated=True)
        if was_pressed is None:
            return
        hit = self._hit_visible_index(y)
        if hit == was_pressed:
            cat = self._categories[hit]
            if cat == self._active_category:
                self._trigger_feedback_wake(hit)
                self._refresh_targets(animated=True)
            elif self.on_select_category is not None:
                self.on_select_category(cat)

    def _on_press_cancelled(self, _gesture: Gtk.GestureClick) -> None:
        if self._pressed_index is not None:
            self._pressed_index = None
            self._refresh_targets(animated=True)

    def _on_scroll(self, ctrl: Gtk.EventControllerScroll, dx: float, dy: float) -> bool:
        unit = ctrl.get_unit() if hasattr(ctrl, "get_unit") else None
        return self.handle_type_wheel(dx, dy, unit=unit)

    def _handle_hover_index(self, next_idx: int) -> None:
        prev = self._hovered_index
        self._hovered_index = next_idx
        self._is_pointer_inside = True
        self._cancel_sleep_timer()

        self._show_bubble(next_idx)
        self._refresh_targets(animated=True)

        # Directional neighbor stagger when sweeping pointer across visible dots (A05/A22/A23)
        if prev is not None and prev != next_idx and V15Motion.is_enabled():
            direction = 1 if next_idx > prev else -1
            start = self._window_start(self._category_index(self._active_category))
            for j in range(start, start + V15Tokens.Dots.VISIBLE_COUNT):
                dist = abs(j - next_idx)
                if dist > 2:
                    continue
                step_dir = direction if j == next_idx else (1 if j > next_idx else -1)
                delay = dist * V15Tokens.Dots.HOVER_STAGGER_PER_STEP + (
                    0.0 if step_dir == direction else V15Tokens.Dots.HOVER_STAGGER_REVERSE_PENALTY
                )
                peak = 1.80 if j == next_idx else 1.40
                self._start_dot_pulse(
                    j,
                    from_scale=1.05,
                    peak_scale=peak,
                    peak_opacity=1.0,
                    duration_s=V15Tokens.Dots.HOVER_STAGGER_DURATION,
                    delay_s=delay,
                )
            self._ensure_tick()

    # ------------------------------------------------------------------
    # State & Animation Engine
    # ------------------------------------------------------------------

    def _category_index(self, cat: LogicalCategory) -> int:
        try:
            return self._categories.index(cat)
        except ValueError:
            return 0

    def _window_start(self, active_idx: int) -> int:
        return max(0, min(len(self._categories) - V15Tokens.Dots.VISIBLE_COUNT, active_idx - 2))

    def _trigger_feedback_wake(self, cat_index: int) -> None:
        self._is_feedback_awake = True
        self._show_bubble(cat_index)
        self._schedule_sleep_timer()

    def _schedule_sleep_if_dormant(self) -> None:
        if self._is_pointer_inside or self._keyboard_focused_index is not None:
            return
        self._is_feedback_awake = True
        self._schedule_sleep_timer()

    def _cancel_sleep_timer(self) -> None:
        if self._sleep_timer_id:
            GLib.source_remove(self._sleep_timer_id)
            self._sleep_timer_id = 0

    def _schedule_sleep_timer(self) -> None:
        self._cancel_sleep_timer()
        delay_ms = int(round(V15Tokens.Dots.SLEEP_DELAY * 1000))
        self._sleep_timer_id = GLib.timeout_add(delay_ms, self._on_sleep_timeout)

    def _on_sleep_timeout(self) -> bool:
        self._sleep_timer_id = 0
        self._is_feedback_awake = False
        if not self._is_pointer_inside and self._keyboard_focused_index is None:
            if self._bubble is not None:
                self._bubble.hide_bubble(immediate=False)
        self._refresh_targets(animated=True)
        return False

    def _show_bubble(self, index: int) -> None:
        if self._bubble is None or not (0 <= index < len(self._categories)):
            return
        active_idx = self._category_index(self._active_category)
        start = self._window_start(active_idx)
        if not (start <= index < start + V15Tokens.Dots.VISIBLE_COUNT):
            return
        cat = self._categories[index]
        count = self._counts.get(cat, 0)
        slot_i = index - start
        target_y = self._window_top_y() + slot_i * V15Tokens.Dots.STEP_HEIGHT - 4.0
        self._bubble.show_bubble(f"{cat.label} · {count}", target_y)

    def _play_switch_stagger(self, next_idx: int) -> None:
        start = self._window_start(next_idx)
        for j in range(start, start + V15Tokens.Dots.VISIBLE_COUNT):
            dist = abs(j - next_idx)
            delay = dist * V15Tokens.Dots.SWITCH_PULSE_PER_STEP
            peak = 2.05 if j == next_idx else 1.55
            self._start_dot_pulse(
                j,
                from_scale=1.0,
                peak_scale=peak,
                peak_opacity=1.0,
                duration_s=V15Tokens.Dots.SWITCH_PULSE_DURATION,
                delay_s=delay,
            )
        self._ensure_tick()

    def _start_dot_pulse(
        self,
        idx: int,
        from_scale: float,
        peak_scale: float,
        peak_opacity: float,
        duration_s: float,
        delay_s: float,
    ) -> None:
        st = self._dot_states[idx]
        now = GLib.get_monotonic_time()
        st.pulse_active = True
        st.pulse_start_us = now + int(round(delay_s * 1_000_000))
        st.pulse_dur_us = max(1, int(round(duration_s * 1_000_000)))
        st.pulse_from_scale = from_scale
        st.pulse_peak_scale = peak_scale
        st.pulse_peak_opacity = peak_opacity

    def _target_for_dot(self, idx: int, active_idx: int, start: int) -> tuple[float, float]:
        dots = V15Tokens.Dots
        visible = start <= idx < start + dots.VISIBLE_COUNT
        is_active = idx == active_idx
        is_empty = self._counts.get(self._categories[idx], 0) == 0
        is_edge = (idx == start and start > 0) or (
            idx == start + dots.VISIBLE_COUNT - 1 and start + dots.VISIBLE_COUNT < len(self._categories)
        )
        is_hovered = self._hovered_index == idx
        is_pressed = self._pressed_index == idx
        is_focused = self._keyboard_focused_index == idx
        awake = self._is_awake

        if is_pressed:
            scale = dots.PRESS_SCALE
        elif awake:
            if is_active:
                scale = dots.HOVER_ACTIVE_SCALE if is_hovered else dots.AWAKE_ACTIVE_SCALE
            elif is_hovered or is_focused:
                scale = dots.HOVER_SCALE
            else:
                scale = dots.AWAKE_SCALE
        else:
            if is_active:
                scale = dots.IDLE_ACTIVE_SCALE
            elif is_edge:
                scale = dots.IDLE_EDGE_SCALE
            else:
                scale = dots.IDLE_SCALE

        if not visible:
            opacity = 0.0
        elif awake:
            if is_active or is_hovered or is_focused:
                opacity = dots.AWAKE_ACTIVE_OPACITY
            elif is_empty:
                opacity = dots.AWAKE_EMPTY_OPACITY
            else:
                opacity = dots.AWAKE_OPACITY
        else:
            if is_active:
                opacity = dots.IDLE_ACTIVE_OPACITY
            elif is_empty:
                opacity = dots.IDLE_EMPTY_OPACITY
            else:
                opacity = dots.IDLE_OPACITY

        return scale, opacity

    def _refresh_targets(self, animated: bool) -> None:
        dots = V15Tokens.Dots
        active_idx = self._category_index(self._active_category)
        start = self._window_start(active_idx)
        target_track_y = -float(start) * dots.STEP_HEIGHT
        use_anim = animated and V15Motion.is_enabled() and self.get_mapped()
        now = GLib.get_monotonic_time()
        need_tick = False

        if not use_anim:
            self._track_offset_y = target_track_y
            self._track_from_y = target_track_y
            self._track_to_y = target_track_y
            self._track_dur_us = 0
        elif abs(target_track_y - self._track_to_y) > 0.2:
            self._track_from_y = self._track_offset_y
            self._track_to_y = target_track_y
            self._track_start_us = now
            self._track_dur_us = int(round(dots.TRACK_SLIDE_DURATION * 1_000_000))
            need_tick = True

        scale_dur_us = int(round(dots.SCALE_DURATION * 1_000_000))
        op_dur_us = int(round(dots.OPACITY_DURATION * 1_000_000))

        for idx, st in enumerate(self._dot_states):
            t_scale, t_op = self._target_for_dot(idx, active_idx, start)
            if not use_anim:
                st.scale = st.scale_from = st.scale_to = t_scale
                st.opacity = st.opacity_from = st.opacity_to = t_op
                st.scale_dur_us = 0
                st.opacity_dur_us = 0
                st.pulse_active = False
            else:
                if abs(t_scale - st.scale_to) > 1e-3:
                    st.scale_from = st.scale
                    st.scale_to = t_scale
                    st.scale_start_us = now
                    st.scale_dur_us = scale_dur_us
                    need_tick = True
                if abs(t_op - st.opacity_to) > 1e-3:
                    st.opacity_from = st.opacity
                    st.opacity_to = t_op
                    st.opacity_start_us = now
                    st.opacity_dur_us = op_dur_us
                    need_tick = True
                if st.pulse_active:
                    need_tick = True

        if need_tick:
            self._ensure_tick()
        self.queue_draw()

    def _ensure_tick(self) -> None:
        if self._tick_id or not self.get_mapped():
            return
        self._tick_id = self.add_tick_callback(self._on_tick)

    def _stop_tick(self) -> None:
        if self._tick_id:
            try:
                self.remove_tick_callback(self._tick_id)
            except Exception:
                pass
            self._tick_id = 0

    def _on_tick(self, _widget: Gtk.Widget, _clock: object) -> bool:
        now = GLib.get_monotonic_time()
        dots = V15Tokens.Dots
        still = False

        if self._track_dur_us > 0:
            raw = max(0.0, min(1.0, (now - self._track_start_us) / float(self._track_dur_us)))
            eased = dots.TRACK_SLIDE_CURVE.evaluate(raw)
            self._track_offset_y = self._track_from_y + (self._track_to_y - self._track_from_y) * eased
            if raw >= 1.0:
                self._track_offset_y = self._track_to_y
                self._track_dur_us = 0
            else:
                still = True

        for st in self._dot_states:
            if st.scale_dur_us > 0:
                raw = max(0.0, min(1.0, (now - st.scale_start_us) / float(st.scale_dur_us)))
                eased = dots.SCALE_CURVE.evaluate(raw)
                st.scale = st.scale_from + (st.scale_to - st.scale_from) * eased
                if raw >= 1.0:
                    st.scale = st.scale_to
                    st.scale_dur_us = 0
                else:
                    still = True

            if st.opacity_dur_us > 0:
                raw = max(0.0, min(1.0, (now - st.opacity_start_us) / float(st.opacity_dur_us)))
                st.opacity = st.opacity_from + (st.opacity_to - st.opacity_from) * raw
                if raw >= 1.0:
                    st.opacity = st.opacity_to
                    st.opacity_dur_us = 0
                else:
                    still = True

            if st.pulse_active:
                if now >= st.pulse_start_us + st.pulse_dur_us:
                    st.pulse_active = False
                else:
                    still = True

        self.queue_draw()
        if not still:
            self._tick_id = 0
            return False
        return True

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 1.0 or h < 1.0:
            return

        dots = V15Tokens.Dots
        win_y = self._window_top_y()
        win_rect = Graphene.Rect().init(0.0, win_y, dots.COLUMN_WIDTH, dots.WINDOW_HEIGHT)

        active_idx = self._category_index(self._active_category)
        start = self._window_start(active_idx)
        now = GLib.get_monotonic_time()
        cx = dots.COLUMN_WIDTH * 0.5
        base_r = dots.DOT_DIAMETER * 0.5

        snapshot.push_clip(win_rect)
        for idx, st in enumerate(self._dot_states):
            cy = win_y + self._track_offset_y + (idx + 0.5) * dots.STEP_HEIGHT
            if cy < win_y - dots.STEP_HEIGHT or cy > win_y + dots.WINDOW_HEIGHT + dots.STEP_HEIGHT:
                continue

            scale = st.scale
            opacity = st.opacity

            if st.pulse_active and now >= st.pulse_start_us:
                raw = max(0.0, min(1.0, (now - st.pulse_start_us) / float(st.pulse_dur_us)))
                if raw < 0.35:
                    u = raw / 0.35
                    u_eased = 1.0 - (1.0 - u) * (1.0 - u)
                    scale = st.pulse_from_scale + (st.pulse_peak_scale - st.pulse_from_scale) * u_eased
                    opacity = max(0.45, st.opacity) + (st.pulse_peak_opacity - max(0.45, st.opacity)) * u_eased
                else:
                    u = (raw - 0.35) / 0.65
                    u_eased = 1.0 - (1.0 - u) * (1.0 - u)
                    scale = st.pulse_peak_scale + (st.scale_to - st.pulse_peak_scale) * u_eased
                    opacity = st.pulse_peak_opacity + (st.opacity_to - st.pulse_peak_opacity) * u_eased

            if opacity <= 0.005:
                continue

            is_active = idx == active_idx
            is_visible = start <= idx < start + dots.VISIBLE_COUNT

            # Keyboard focus-visible outline (`1px solid #ffffff99`, radius 9)
            if is_visible and self._keyboard_focused_index == idx:
                cell_y = win_y + self._track_offset_y + idx * dots.STEP_HEIGHT
                append_rounded_border(
                    snapshot,
                    6.0,
                    cell_y + 4.0,
                    dots.COLUMN_WIDTH - 12.0,
                    dots.STEP_HEIGHT - 8.0,
                    9.0,
                    1.0,
                    ColorRGBA(1.0, 1.0, 1.0, 0.60),
                )

            r = max(0.5, base_r * scale)

            # Soft active dot glow (pure soft radial around dot itself; ZERO rings/ripples)
            if self._glow_enabled and is_active and is_visible:
                glow_spec = dots.AWAKE_ACTIVE_GLOW if self._is_awake else dots.IDLE_ACTIVE_GLOW
                append_rounded_shadow(
                    snapshot,
                    cx - r,
                    cy - r,
                    r * 2.0,
                    r * 2.0,
                    r,
                    glow_spec,
                    alpha_scale=opacity,
                )

            if is_active:
                base_c = dots.DARK_ACTIVE_DOT_COLOR if self._is_dark else dots.LIGHT_ACTIVE_DOT_COLOR
            else:
                base_c = dots.DARK_DOT_COLOR if self._is_dark else dots.LIGHT_DOT_COLOR
            pb = Gsk.PathBuilder.new()
            pb.add_circle(Graphene.Point().init(cx, cy), r)
            snapshot.append_fill(pb.to_path(), Gsk.FillRule.WINDING, base_c.scaled_alpha(opacity).to_gdk())

        snapshot.pop()
