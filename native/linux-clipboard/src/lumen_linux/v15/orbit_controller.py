"""V15 Linux Orbit Controller — single logical bottom rail spanning 1..N per-display viewports.

Implements Paste Lumen V15 (`README-Lumen-V15.md` §3, §4, §14, §16.4, §17, §18, §19):
- Single shared `V15OrbitRailState` across 1..N transparent borderless GTK4 viewport windows
  (Wayland `gtk4-layer-shell`, X11 EWMH, or honest single-screen Wayland `xdg-shell` fallback).
- Optical Dots 3.0 mounted strictly on the leftmost participating viewport (`38` DIP column).
- Global horizontal rail coordinate space (`rail_range_lower .. rail_range_upper`), zero mirroring,
  with virtualized per-display card mounting (`rail_range ± (card_w + gap)`).
- Hover coalescing (`36ms` bezel-crossing debounce), hover-aligns-selection, `near` (±1) lift.
- Two-phase Soft Dissolution: immediate store delete + non-interactive reservation slot locked
  until `920ms` hold & all tail particles extinguish (`180ms` when particles disabled) -> `420ms`
  continuous width+gap reflow; Reduce Motion & offscreen items remove immediately.
- Live capture aggregation (`900ms` soft particle convergence + `460ms` horizontal shift of existing
  cards; preserves selection unless empty; preserves scrolled viewport anchor; cross-category dot
  pulse without switching filter; never auto-pops Orbit when hidden).
- Undo restoration (`Ctrl+Z` / Toast button): reclaims active reservation slot in-place during
  dissolve/reflow, or reinserts at original logical sequence position with reverse aggregation.
- Full README §3.3 keyboard map (`Esc` chain, `Tab`/`Shift+Tab` Dots <-> Card <-> Close,
  `↑`/`↓`, `←`/`→`, `Home`/`End`, `Enter`, `Space`, `Delete`/`BackSpace`, `1..9`, `Ctrl+Z`,
  `Alt+Enter`, `Alt+V`) and native GTK4 `PopoverMenu` context menu.
"""

from __future__ import annotations

import math
from dataclasses import dataclass, field
from enum import Enum
from typing import Callable, Optional

from gi.repository import Graphene, Gsk

from ..api import ClipboardStore
from ..capabilities import Gdk, Gio, GLib, Gtk
from ..models import ClipboardItem
from .identity import LogicalCategory, V15ContentIdentityRegistry
from .quicklook_window import V15QuickLookSource, V15QuickLookWindow
from .materials import V15OrbitBackdropWidget, V15ToastBannerWidget
from .optical_dots import V15OpticalDotBubbleWidget, V15OpticalDotsWidget
from .orbit_particles import (
    V15CardSnapshot,
    V15OrbitAmbientParticlesWidget,
    V15OrbitParticleEngine,
    V15OrbitParticlesOverlayWidget,
    V15Rect,
)
from .orbit_rail import V15OrbitCardItem, V15OrbitRailViewport
from .platform_orbit import (
    V15LinuxPlatformOrbitHelper,
    V15LinuxViewportDescriptor,
    V15PlatformCapabilityReport,
)
from .tokens import V15Color, V15CubicBezier, V15CssProvider, V15Motion, V15Tokens


# ---------------------------------------------------------------------------
# Logical Slot Model (Shared Across All Participating Viewports)
# ---------------------------------------------------------------------------


@dataclass
class V15OrbitReservationSlot:
    """Non-interactive physical footprint holding a dissolving card's slot until reflow."""

    item_id: str
    item: ClipboardItem
    width: float
    gap: float
    reflow_anim_id: Optional[str] = None
    is_reflowing: bool = False


@dataclass
class V15OrbitRailSlot:
    """Either a live card slot or a dissolving/reflowing reservation slot."""

    item: Optional[ClipboardItem] = None
    reservation: Optional[V15OrbitReservationSlot] = None

    @property
    def is_live(self) -> bool:
        return self.item is not None and self.reservation is None

    @property
    def is_reservation(self) -> bool:
        return self.reservation is not None

    @property
    def item_id(self) -> str:
        if self.item is not None:
            return self.item.id
        if self.reservation is not None:
            return self.reservation.item_id
        return ""

    @classmethod
    def live(cls, item: ClipboardItem) -> "V15OrbitRailSlot":
        return cls(item=item, reservation=None)

    @classmethod
    def reserved(cls, res: V15OrbitReservationSlot) -> "V15OrbitRailSlot":
        return cls(item=None, reservation=res)


@dataclass
class V15OrbitRailState:
    visible: bool = False
    active_filter: LogicalCategory = LogicalCategory.ALL
    selected_clip_id: Optional[str] = None
    scroll_offset: float = 0.0
    per_filter_offsets: dict[LogicalCategory, float] = field(default_factory=dict)
    topology_revision: int = 0
    animation_epoch: int = 0

    card_width: float = 200.0
    card_height: float = 242.0
    card_origin_y: float = V15Tokens.Rail.PADDING_TOP

    def update_metrics(self, descriptors: list[V15LinuxViewportDescriptor]) -> None:
        if not descriptors:
            return
        ref = next((d for d in descriptors if d.is_primary_viewport), descriptors[0])
        common_h = float(min(d.panel_height for d in descriptors))
        self.card_width = V15Tokens.Card.width(ref.rail_span_width)
        self.card_height = V15Tokens.Card.height(common_h)
        available_v = max(
            self.card_height,
            common_h - V15Tokens.Rail.PADDING_TOP - V15Tokens.Rail.PADDING_BOTTOM,
        )
        self.card_origin_y = V15Tokens.Rail.PADDING_TOP + math.floor((available_v - self.card_height) * 0.5)

    def remember_scroll_offset(self, offset: float, category: LogicalCategory) -> None:
        self.scroll_offset = max(0.0, float(offset))
        self.per_filter_offsets[category] = self.scroll_offset

    def saved_scroll_offset(self, category: LogicalCategory) -> float:
        return self.per_filter_offsets.get(category, 0.0)


class _KeyboardFocusKind(Enum):
    NONE = "none"
    DOTS = "dots"
    CARD = "card"
    CLOSE = "close"


@dataclass(frozen=True)
class _KeyboardFocusTarget:
    kind: _KeyboardFocusKind = _KeyboardFocusKind.NONE
    item_id: Optional[str] = None


# ---------------------------------------------------------------------------
# Internal GPU-Native Helpers (Window Enter/Exit Slide + Category Exit Ghost)
# ---------------------------------------------------------------------------


class _V15OrbitSlideHost(Gtk.Widget):
    """Translates & fades the entire Orbit viewport smoothly on Wayland, X11, and Xvfb."""

    def __init__(self, child: Gtk.Widget) -> None:
        super().__init__()
        self.set_hexpand(True)
        self.set_vexpand(True)
        self.set_overflow(Gtk.Overflow.HIDDEN)

        self._child: Optional[Gtk.Widget] = child
        self._child.set_parent(self)

        self._offset_y: float = 0.0
        self._opacity: float = 1.0
        self._from_y: float = 0.0
        self._to_y: float = 0.0
        self._from_op: float = 1.0
        self._to_op: float = 1.0
        self._start_us: int = 0
        self._dur_us: int = 0
        self._curve: V15CubicBezier = V15Tokens.Shell.ENTER_CURVE
        self._on_done: Optional[Callable[[], None]] = None
        self._tick_id: int = 0

    def do_size_allocate(self, width: int, height: int, baseline: int) -> None:
        if self._child is None:
            return
        t = Gsk.Transform.new()
        if abs(self._offset_y) > 0.1:
            t = t.translate(Graphene.Point().init(0.0, self._offset_y))
        self._child.allocate(width, height, baseline, t)

    def do_measure(self, orientation: Gtk.Orientation, for_size: int) -> tuple[int, int, int, int]:
        if self._child is None:
            return (0, 0, -1, -1)
        return self._child.measure(orientation, for_size)

    def do_dispose(self) -> None:
        self.cancel_animation()
        if self._child is not None:
            self._child.unparent()
            self._child = None
        Gtk.Widget.do_dispose(self)

    def cancel_animation(self) -> None:
        if self._tick_id:
            try:
                self.remove_tick_callback(self._tick_id)
            except Exception:
                pass
            self._tick_id = 0
        self._on_done = None

    def set_immediate(self, offset_y: float, opacity: float) -> None:
        self.cancel_animation()
        self._offset_y = float(offset_y)
        self._opacity = max(0.0, min(1.0, float(opacity)))
        if self._child is not None:
            self._child.set_opacity(self._opacity)
        self.queue_allocate()

    def animate_to(
        self,
        *,
        from_y: Optional[float] = None,
        to_y: float,
        from_opacity: Optional[float] = None,
        to_opacity: float,
        duration_s: float,
        curve: V15CubicBezier,
        on_done: Optional[Callable[[], None]] = None,
    ) -> None:
        self.cancel_animation()
        if from_y is not None:
            self._offset_y = float(from_y)
        if from_opacity is not None:
            self._opacity = max(0.0, min(1.0, float(from_opacity)))
            if self._child is not None:
                self._child.set_opacity(self._opacity)

        if duration_s <= 0.001 or not V15Motion.is_enabled() or not self.get_mapped():
            self.set_immediate(to_y, to_opacity)
            if on_done is not None:
                on_done()
            return

        self._from_y = self._offset_y
        self._to_y = float(to_y)
        self._from_op = self._opacity
        self._to_op = max(0.0, min(1.0, float(to_opacity)))
        self._start_us = GLib.get_monotonic_time()
        self._dur_us = max(1, int(round(duration_s * 1_000_000)))
        self._curve = curve
        self._on_done = on_done
        self.queue_allocate()
        self._tick_id = self.add_tick_callback(self._on_tick)

    def _on_tick(self, _widget: Gtk.Widget, _clock: object) -> bool:
        now = GLib.get_monotonic_time()
        raw = max(0.0, min(1.0, (now - self._start_us) / float(self._dur_us)))
        eased = self._curve.evaluate(raw)
        self._offset_y = self._from_y + (self._to_y - self._from_y) * eased
        self._opacity = max(0.0, min(1.0, self._from_op + (self._to_op - self._from_op) * eased))
        if self._child is not None:
            self._child.set_opacity(self._opacity)
        self.queue_allocate()
        if raw >= 1.0:
            self._tick_id = 0
            cb = self._on_done
            self._on_done = None
            if cb is not None:
                cb()
            return False
        return True


class _V15CategoryGhostWidget(Gtk.Widget):
    """GPU-native `Gsk.RenderNode` fading ghost for 190ms category exit slides (zero CPU readback)."""

    def __init__(self) -> None:
        super().__init__()
        self.set_can_target(False)
        self.set_focusable(False)
        self.set_hexpand(True)
        self.set_vexpand(True)
        self.set_overflow(Gtk.Overflow.HIDDEN)

        self._node: Optional[Gsk.RenderNode] = None
        self._origin_x: float = 0.0
        self._target_dy: float = 0.0
        self._cur_dy: float = 0.0
        self._opacity: float = 0.0
        self._start_us: int = 0
        self._dur_us: int = 0
        self._tick_id: int = 0

    def do_dispose(self) -> None:
        self.clear()
        Gtk.Widget.do_dispose(self)

    def clear(self) -> None:
        if self._tick_id:
            try:
                self.remove_tick_callback(self._tick_id)
            except Exception:
                pass
            self._tick_id = 0
        self._node = None
        self._opacity = 0.0
        self.queue_draw()

    def play_exit_from(self, rail_widget: Gtk.Widget, origin_x: float, moving_down: bool) -> None:
        self.clear()
        if not V15Motion.is_enabled() or not rail_widget.get_mapped():
            return
        w = rail_widget.get_width()
        h = rail_widget.get_height()
        if w <= 2 or h <= 2:
            return
        try:
            snap = Gtk.Snapshot.new()
            paintable = Gtk.WidgetPaintable.new(rail_widget)
            paintable.snapshot(snap, float(w), float(h))
            node = snap.to_node()
        except Exception:
            return
        if node is None:
            return

        r = V15Tokens.Rail
        self._node = node
        self._origin_x = float(origin_x)
        self._target_dy = -r.CATEGORY_EXIT_OFFSET_Y if moving_down else r.CATEGORY_EXIT_OFFSET_Y
        self._cur_dy = 0.0
        self._opacity = 1.0
        self._start_us = GLib.get_monotonic_time()
        self._dur_us = max(1, int(round(r.CATEGORY_EXIT_DURATION * 1_000_000)))
        self._tick_id = self.add_tick_callback(self._on_tick)
        self.queue_draw()

    def _on_tick(self, _widget: Gtk.Widget, _clock: object) -> bool:
        now = GLib.get_monotonic_time()
        raw = max(0.0, min(1.0, (now - self._start_us) / float(self._dur_us)))
        eased = V15Tokens.Rail.CATEGORY_EXIT_CURVE.evaluate(raw)
        self._cur_dy = self._target_dy * eased
        self._opacity = max(0.0, 1.0 - eased)
        self.queue_draw()
        if raw >= 1.0:
            self._tick_id = 0
            self._node = None
            return False
        return True

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        if self._node is None or self._opacity <= 0.005:
            return
        w = float(self.get_width())
        h = float(self.get_height())
        if w <= 1.0 or h <= 1.0:
            return
        snapshot.push_clip(Graphene.Rect().init(self._origin_x, 0.0, max(1.0, w - self._origin_x), h))
        snapshot.push_opacity(self._opacity)
        snapshot.save()
        snapshot.translate(Graphene.Point().init(self._origin_x, self._cur_dy))
        snapshot.append_node(self._node)
        snapshot.restore()
        snapshot.pop()
        snapshot.pop()


# ---------------------------------------------------------------------------
# Per-Display Transparent Borderless Orbit Viewport Window
# ---------------------------------------------------------------------------


class V15OrbitViewport:
    """One participating display's transparent borderless bottom-edge GTK4 window."""

    def __init__(
        self,
        descriptor: V15LinuxViewportDescriptor,
        application: Optional[Gtk.Application],
        platform_helper: V15LinuxPlatformOrbitHelper,
    ) -> None:
        self.descriptor = descriptor
        self._platform = platform_helper
        self.mounted_cards: dict[str, V15OrbitCardItem] = {}
        self.was_active_since_show: bool = False

        self.window = Gtk.Window(application=application, title="Lumen Orbit")
        self.window.add_css_class("v15-orbit-window")
        self.window.set_decorated(False)
        self.window.set_resizable(False)
        self.window.set_hide_on_close(True)

        # Must configure gtk4-layer-shell BEFORE window realization.
        self._platform.prepare_before_realize(self.window, descriptor)

        self.root_overlay = Gtk.Overlay()
        self.root_overlay.set_hexpand(True)
        self.root_overlay.set_vexpand(True)
        self.root_overlay.set_overflow(Gtk.Overflow.HIDDEN)

        # Layer 1: Optical backdrop (.orbit + :before + :after)
        self.backdrop_view = V15OrbitBackdropWidget()
        self.root_overlay.set_child(self.backdrop_view)

        # Layer 2: Ambient floating dust motes (non-interactive)
        self.ambient_particles = V15OrbitAmbientParticlesWidget()
        self.root_overlay.add_overlay(self.ambient_particles)

        # Layer 3: Optical Dots 3.0 (leftmost display only) + Clipped Rail Viewport
        self.dots_bubble = V15OpticalDotBubbleWidget()
        self.optical_dots = V15OpticalDotsWidget(bubble=self.dots_bubble)
        self.rail_viewport = V15OrbitRailViewport()

        self._main_row = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=0)
        self._main_row.set_hexpand(True)
        self._main_row.set_vexpand(True)
        self._main_row.append(self.optical_dots)
        self._main_row.append(self.rail_viewport)
        self.root_overlay.add_overlay(self._main_row)

        # Layer 4: Category exit ghost (non-interactive)
        self.category_ghost = _V15CategoryGhostWidget()
        self.root_overlay.add_overlay(self.category_ghost)

        # Layer 5: Floating Optical Dot label bubble (non-interactive, left: 37px)
        self.root_overlay.add_overlay(self.dots_bubble)

        # Layer 6: Soft dissolution / capture particle overlay (non-interactive)
        self.particles_overlay = V15OrbitParticlesOverlayWidget()
        self.root_overlay.add_overlay(self.particles_overlay)

        # Layer 7: Floating toast banner
        self.toast_view = V15ToastBannerWidget()
        self.root_overlay.add_overlay(self.toast_view)

        self.slide_host = _V15OrbitSlideHost(self.root_overlay)
        self.window.set_child(self.slide_host)

        self.window.connect("map", self._on_window_mapped)
        self.apply_descriptor(descriptor)

    def _on_window_mapped(self, _win: Gtk.Window) -> None:
        self._platform.apply_window_geometry(self.window, self.descriptor)

    def apply_descriptor(self, next_desc: V15LinuxViewportDescriptor) -> None:
        self.descriptor = next_desc
        dots_w = V15Tokens.Rail.LEFT_SHIFT_FOR_DOTS if next_desc.shows_optical_dots else 0.0
        self.optical_dots.set_visible(next_desc.shows_optical_dots)
        self.dots_bubble.set_visible(next_desc.shows_optical_dots)
        self.ambient_particles.left_clip_x = dots_w
        self.particles_overlay.rail_range_lower = next_desc.rail_range_lower
        self.particles_overlay.rail_origin_offset_x = dots_w
        self._platform.apply_window_geometry(self.window, next_desc)

    def apply_appearance(self, is_dark: bool, particles_enabled: bool, glow_enabled: bool, is_visible: bool) -> None:
        if is_dark:
            self.window.add_css_class("v15-dark")
        else:
            self.window.remove_css_class("v15-dark")
        self.backdrop_view.apply_appearance(is_dark=is_dark, glow_enabled=glow_enabled)
        self.ambient_particles.set_active(is_visible, particles_enabled=particles_enabled, glow_enabled=glow_enabled)
        self.optical_dots.apply_appearance(is_dark=is_dark, glow_enabled=glow_enabled)

    def teardown(self) -> None:
        self.slide_host.cancel_animation()
        self.category_ghost.clear()
        self.ambient_particles.stop()
        self.optical_dots.reset_transient_state()
        self.particles_overlay.detach_engine()
        for card in list(self.mounted_cards.values()):
            self.rail_viewport.unmount_card(card)
        self.mounted_cards.clear()
        self._platform.forget_window(self.window)
        try:
            self.window.set_hide_on_close(False)
            self.window.set_visible(False)
            self.window.destroy()
        except Exception:
            pass


# ---------------------------------------------------------------------------
# V15 Orbit Controller (Strict V15 Rewrite, Zero Legacy V7 UI Reuse)
# ---------------------------------------------------------------------------


class V15OrbitController:
    """Strict Paste Lumen V15 Linux GTK4 Orbit controller."""

    def __init__(self, application: Optional[Gtk.Application] = None) -> None:
        V15CssProvider.ensure_installed()

        self._app = application
        self._store = ClipboardStore.shared()
        self._platform = V15LinuxPlatformOrbitHelper()
        self._particle_engine = V15OrbitParticleEngine()

        self._state = V15OrbitRailState()
        self._viewports: list[V15OrbitViewport] = []
        self._slots: list[V15OrbitRailSlot] = []
        self._aggregating_ids: set[str] = set()
        self._capability_report: Optional[V15PlatformCapabilityReport] = None

        self._hovered_card_id: Optional[str] = None
        self._hover_clear_timer_id: int = 0
        self._keyboard_focus = _KeyboardFocusTarget()
        self._scroll_anim_id: Optional[str] = None
        self._transition_token: int = 0
        self._is_context_menu_open: bool = False
        self._active_popover: Optional[Gtk.PopoverMenu] = None
        self._suppress_next_items_reconcile: bool = False
        self._focus_loss_timer_id: int = 0

        # Live OS clipboard / polling capture while Orbit is open (§16.4)
        self._clipboard_signal_id: int = 0
        self._clipboard_debounce_id: int = 0
        self._live_poll_timer_id: int = 0

        # Monitor hot-plug listener
        self._monitors_model: Optional[Gio.ListModel] = None
        self._monitors_signal_id: int = 0

        # Public callbacks compatible with `app.py`
        self.on_open_workspace: Optional[Callable[[], None]] = None
        self.on_open_workspace_with_selection: Optional[Callable[[Optional[str]], None]] = None
        self.get_own_windows: Optional[Callable[[], list[Gtk.Window]]] = None

        self._rebuild_viewports(is_showing=False)
        self._apply_theme_to_all_viewports()

        self._store_obs_id = self._store.add_observer(self._handle_store_event)
        self._connect_monitor_hotplug()

    # ------------------------------------------------------------------
    # Public Properties & Lifecycle API (Compatible with `app.py`)
    # ------------------------------------------------------------------

    @property
    def capability_report(self) -> V15PlatformCapabilityReport:
        if self._capability_report is None:
            _, self._capability_report = self._platform.compute_topology_and_report(log_degradation=False)
        return self._capability_report

    @property
    def is_visible(self) -> bool:
        return self._state.visible

    @property
    def viewports(self) -> list[V15OrbitViewport]:
        return list(self._viewports)

    def own_windows(self) -> list[Gtk.Window]:
        return [vp.window for vp in self._viewports]

    def set_edge_position(self, pos: str) -> None:
        # V15 Orbit is anchored strictly to the bottom contiguous display row (§3.1, §4).
        _ = pos

    def toggle_rail(self) -> None:
        if self._state.visible:
            self.hide_rail(restore_focus=True)
        else:
            self.show_rail()

    def show_rail(self) -> None:
        self._store.ensure_configured_from_local()
        was_visible = self._is_any_window_visible()
        if not was_visible:
            own = self.get_own_windows() if self.get_own_windows is not None else self.own_windows()
            self._platform.capture_foreground_focus(own)

        self._cancel_focus_loss_timer()
        self._suppress_next_items_reconcile = False
        self._transition_token += 1
        token = self._transition_token
        self._state.visible = True
        self._state.animation_epoch += 1

        self._rebuild_viewports(is_showing=False)
        self._slots = [V15OrbitRailSlot.live(it) for it in self._filtered_store_items()]
        self._reconcile_selection()
        self._state.scroll_offset = self._clamped_scroll_offset(
            self._state.saved_scroll_offset(self._state.active_filter)
        )

        self._apply_theme_to_all_viewports()
        for vp in self._viewports:
            vp.was_active_since_show = False
            for card in vp.mounted_cards.values():
                card.reset_paste_confirmation()

        self._sync_mounted_card_slices(animated=False)
        self._update_all_card_states(animated=False)
        self._update_empty_labels()
        self._update_optical_dots(animated=False)

        motion_on = V15Motion.is_enabled()
        for vp in self._viewports:
            if not was_visible or not vp.window.get_visible():
                if motion_on:
                    vp.slide_host.set_immediate(float(vp.descriptor.panel_height), 0.0)
                else:
                    vp.slide_host.set_immediate(0.0, 1.0)
            vp.window.set_visible(True)

        primary = self._primary_viewport
        for vp in self._viewports:
            if vp is not primary:
                vp.window.present()
                self._platform.apply_window_geometry(vp.window, vp.descriptor)
        primary.window.present()
        self._platform.apply_window_geometry(primary.window, primary.descriptor)

        # Re-assert X11 exact positioning on idle after WM maps the windows
        def _reassert_geometry() -> bool:
            if self._transition_token != token or not self._state.visible:
                return False
            for vp in self._viewports:
                self._platform.apply_window_geometry(vp.window, vp.descriptor)
            return False

        GLib.idle_add(_reassert_geometry)

        if motion_on:
            for vp in self._viewports:
                vp.slide_host.animate_to(
                    from_y=float(vp.descriptor.panel_height) if not was_visible else None,
                    to_y=0.0,
                    from_opacity=0.0 if not was_visible else None,
                    to_opacity=1.0,
                    duration_s=V15Tokens.Shell.ENTER_DURATION,
                    curve=V15Tokens.Shell.ENTER_CURVE,
                )
            if not was_visible:
                self._animate_cards_arrival_stagger()
        else:
            for vp in self._viewports:
                vp.slide_host.set_immediate(0.0, 1.0)

        if not self._store.is_refreshing_items:
            self._store.refresh_items()
        self._start_live_capture_watchers()

    def hide_rail(self, restore_focus: bool = True) -> None:
        if not self._state.visible and not self._is_any_window_visible():
            return
        self._transition_token += 1
        token = self._transition_token

        self._state.visible = False
        self._dismiss_active_popover()
        self._cancel_focus_loss_timer()

        preview = V15QuickLookWindow.peek_shared()
        if preview is not None and preview.is_preview_visible:
            preview.close_animated(restore_source_focus=False)

        self._state.remember_scroll_offset(self._state.scroll_offset, self._state.active_filter)
        self._stop_live_capture_watchers()
        self._cancel_scroll_animation()
        self._finalize_all_pending_reservations()
        self._particle_engine.stop_all()
        self._clear_transient_interactions()

        for vp in self._viewports:
            vp.ambient_particles.stop()
            vp.optical_dots.reset_transient_state()
            vp.toast_view.dismiss(immediate=True)
            vp.category_ghost.clear()

        def _complete_hide() -> None:
            if self._transition_token != token:
                return
            for vp in self._viewports:
                vp.window.set_visible(False)
                vp.slide_host.set_immediate(0.0, 1.0)
            if restore_focus:
                self._platform.restore_foreground_focus()

        if V15Motion.is_enabled() and self._viewports:
            remaining = [len(self._viewports)]

            def _one_done() -> None:
                remaining[0] -= 1
                if remaining[0] <= 0:
                    _complete_hide()

            for vp in self._viewports:
                vp.slide_host.animate_to(
                    to_y=float(vp.descriptor.panel_height),
                    to_opacity=0.0,
                    duration_s=V15Tokens.Shell.EXIT_DURATION,
                    curve=V15Tokens.Shell.EXIT_CURVE,
                    on_done=_one_done,
                )
        else:
            _complete_hide()

    def shutdown(self) -> None:
        self._state.visible = False
        self._dismiss_active_popover()
        self._cancel_focus_loss_timer()
        self._stop_live_capture_watchers()
        self._cancel_hover_clear_timer()
        self._cancel_scroll_animation()
        self._finalize_all_pending_reservations()
        self._particle_engine.stop_all()
        self._disconnect_monitor_hotplug()
        if self._store_obs_id:
            self._store.remove_observer(self._store_obs_id)
            self._store_obs_id = ""
        for vp in self._viewports:
            vp.teardown()
        self._viewports.clear()

    # ------------------------------------------------------------------
    # Internal Viewport Accessors
    # ------------------------------------------------------------------

    @property
    def _leftmost_viewport(self) -> V15OrbitViewport:
        return self._viewports[0]

    @property
    def _primary_viewport(self) -> V15OrbitViewport:
        return next((vp for vp in self._viewports if vp.descriptor.is_primary_viewport), self._viewports[0])

    def _is_any_window_visible(self) -> bool:
        return any(vp.window.get_visible() for vp in self._viewports)

    @property
    def _live_items(self) -> list[ClipboardItem]:
        return [slot.item for slot in self._slots if slot.item is not None and slot.reservation is None]

    @property
    def _total_viewport_rail_span(self) -> float:
        if not self._viewports:
            return 1402.0
        return max(1.0, self._viewports[-1].descriptor.rail_range_upper)

    # ------------------------------------------------------------------
    # Live Clipboard & Server Capture Watchers While Orbit Is Visible (§16.4)
    # ------------------------------------------------------------------

    def _start_live_capture_watchers(self) -> None:
        self._stop_live_capture_watchers()
        display = Gdk.Display.get_default()
        if display is not None:
            try:
                cb = display.get_clipboard()
                self._clipboard_signal_id = cb.connect("changed", self._on_os_clipboard_changed)
            except Exception:
                self._clipboard_signal_id = 0
        self._live_poll_timer_id = GLib.timeout_add(1200, self._on_live_poll_tick)

    def _stop_live_capture_watchers(self) -> None:
        if self._clipboard_signal_id:
            display = Gdk.Display.get_default()
            if display is not None:
                try:
                    display.get_clipboard().disconnect(self._clipboard_signal_id)
                except Exception:
                    pass
            self._clipboard_signal_id = 0
        if self._clipboard_debounce_id:
            GLib.source_remove(self._clipboard_debounce_id)
            self._clipboard_debounce_id = 0
        if self._live_poll_timer_id:
            GLib.source_remove(self._live_poll_timer_id)
            self._live_poll_timer_id = 0

    def _on_os_clipboard_changed(self, _clipboard: Gdk.Clipboard) -> None:
        if not self._state.visible or self._store.is_self_write_suppressed:
            return
        if self._clipboard_debounce_id:
            GLib.source_remove(self._clipboard_debounce_id)
        self._clipboard_debounce_id = GLib.timeout_add(180, self._flush_clipboard_refresh)

    def _flush_clipboard_refresh(self) -> bool:
        self._clipboard_debounce_id = 0
        if self._state.visible and not self._store.is_self_write_suppressed:
            self._store.refresh_items()
        return False

    def _on_live_poll_tick(self) -> bool:
        if not self._state.visible:
            self._live_poll_timer_id = 0
            return False
        if self._store.is_configured and not self._store.is_self_write_suppressed:
            self._store.refresh_items()
        return True

    # ------------------------------------------------------------------
    # Store Events, Live Capture Aggregation & Undo (§16.4, A40–A44, A50)
    # ------------------------------------------------------------------

    def _handle_store_event(self, event: str, payload: object) -> None:
        if event == "items":
            self._update_optical_dots(animated=False)
            if self._suppress_next_items_reconcile:
                self._suppress_next_items_reconcile = False
            elif self._state.visible:
                self._reconcile_slots_with_store(self._filtered_store_items())

        elif event == "items_captured":
            if isinstance(payload, list):
                self._handle_live_captured_items([it for it in payload if isinstance(it, ClipboardItem)])

        elif event == "item_restored":
            if isinstance(payload, tuple) and payload and isinstance(payload[0], ClipboardItem):
                self._handle_restored_item(payload[0])
            elif isinstance(payload, ClipboardItem):
                self._handle_restored_item(payload)

        elif event == "preferences":
            self._apply_theme_to_all_viewports()
            if not V15Motion.is_enabled() or not self._store.preferences.particles:
                self._finalize_all_pending_reservations()
                self._particle_engine.stop_all()
            self._update_all_card_states(animated=False)

    def _handle_live_captured_items(self, captured: list[ClipboardItem]) -> None:
        self._update_optical_dots(animated=True)
        # Never auto-pop Orbit when hidden, and never steal focus (A43, A44)
        if not self._state.visible or not captured:
            return

        reg = V15ContentIdentityRegistry.shared()
        active_filter = self._state.active_filter
        matching: list[ClipboardItem] = []
        non_matching: list[LogicalCategory] = []

        for item in captured:
            cat = reg.logical_category(item)
            if active_filter == LogicalCategory.ALL or cat == active_filter:
                matching.append(item)
            else:
                non_matching.append(cat)

        # Non-matching category: NEVER switch user's active filter; pulse dot only (A41)
        if self._viewports:
            dots = self._leftmost_viewport.optical_dots
            for cat in non_matching:
                dots.pulse_category_dot(cat)

        if not matching:
            return

        self._suppress_next_items_reconcile = True
        was_empty = len(self._live_items) == 0
        old_global_x = self._capture_live_slot_global_x_map()
        scrolled_away = self._state.scroll_offset > V15Tokens.Rail.PRESERVE_VIEWPORT_SCROLL_THRESHOLD

        existing_ids = {s.item_id for s in self._slots}
        inserted: list[ClipboardItem] = []
        for item in reversed(matching):
            if item.id in existing_ids:
                continue
            self._slots.insert(0, V15OrbitRailSlot.live(item))
            existing_ids.add(item.id)
            inserted.append(item)

        if not inserted:
            return

        # Preserve existing selection; select new clip ONLY if list was previously empty (A40)
        if was_empty or self._state.selected_clip_id is None:
            self._state.selected_clip_id = inserted[-1].id if inserted else (
                self._live_items[0].id if self._live_items else None
            )

        # Preserve scrolled viewport anchor when user is browsing older items (A41)
        if scrolled_away:
            added_span = float(len(inserted)) * (self._state.card_width + V15Tokens.Rail.GAP)
            self._state.scroll_offset = self._clamped_scroll_offset(self._state.scroll_offset + added_span)

        self._sync_mounted_card_slices(animated=False)
        self._update_all_card_states(animated=False)
        self._update_empty_labels()

        # Smoothly shift existing visible cards right when inserting at head (A40)
        if not scrolled_away and V15Motion.is_enabled():
            self._animate_horizontal_shift_from(old_global_x, excluding_ids={it.id for it in inserted})

        # Play 900ms soft capture aggregation ONLY when visible in viewport (A40, A41)
        if not scrolled_away:
            for item in inserted:
                self._start_capture_aggregation_if_visible(item)

    def _start_capture_aggregation_if_visible(self, item: ClipboardItem) -> None:
        global_rect = self._global_frame_for_slot_id(item.id)
        if global_rect is None:
            return
        vis_start = self._state.scroll_offset
        vis_end = vis_start + self._total_viewport_rail_span
        if not (global_rect.max_x > vis_start and global_rect.x < vis_end):
            return
        if not V15Motion.is_enabled():
            return

        if self._store.preferences.particles:
            reg = V15ContentIdentityRegistry.shared()
            cat = reg.logical_category(item)
            swatch = V15Color.parse_any(item.effective_text) if cat == LogicalCategory.COLOR else None
            snap = self._capture_snapshot_for_item_id(item.id)

            self._aggregating_ids.add(item.id)
            self._set_mounted_card_opacity(item.id, 0.0)

            def _on_done(iid: str = item.id) -> None:
                self._aggregating_ids.discard(iid)
                self._set_mounted_card_opacity(iid, 1.0)

            task_id = self._particle_engine.start_capture(
                item_id=item.id,
                category=cat,
                swatch_color=swatch,
                snapshot=snap,
                initial_frame=global_rect,
                glow_enabled=self._store.preferences.glow,
                anchor_provider=lambda iid=item.id: self._global_frame_for_slot_id(iid),
                on_finished=_on_done,
            )

            # Newly mounted GTK4 widgets have zero size until first allocation pass;
            # capture real card pixels on the next idle pass so the 138deg feather reveals real content.
            if snap is None:
                def _late_capture(iid: str = item.id, tid: str = task_id) -> bool:
                    if iid not in self._aggregating_ids:
                        return False
                    task = next((t for t in self._particle_engine.field_tasks if t.id == tid), None)
                    if task is None or task.snapshot is not None:
                        return False
                    late_snap = self._capture_snapshot_for_item_id(iid, temporarily_opaque=True)
                    if late_snap is not None:
                        task.snapshot = late_snap
                    return False

                GLib.idle_add(_late_capture)
        else:
            # Particles off, motion on: gentle 300ms rise + fade
            for vp in self._viewports:
                card = vp.mounted_cards.get(item.id)
                if card is not None:
                    vp.rail_viewport.animate_card_gentle_rise(card)

    # ------------------------------------------------------------------
    # Two-Phase Soft Dissolution & 420ms Reflow (§17.2, §18.4, A39, A49–A51)
    # ------------------------------------------------------------------

    def remove_card(self, item_id: str) -> None:
        slot_idx = next(
            (idx for idx, s in enumerate(self._slots) if s.is_live and s.item_id == item_id),
            -1,
        )
        if slot_idx < 0:
            return
        item = self._slots[slot_idx].item
        if item is None:
            return

        # Clear hover / keyboard focus targeting this item immediately
        if self._hovered_card_id == item_id:
            self._hovered_card_id = None
        if self._keyboard_focus.item_id == item_id:
            self._keyboard_focus = _KeyboardFocusTarget()

        global_rect = self._global_frame_for_slot_id(item_id)
        is_visible_in_rail = False
        if global_rect is not None:
            vis_start = self._state.scroll_offset
            vis_end = vis_start + self._total_viewport_rail_span
            is_visible_in_rail = global_rect.max_x > vis_start and global_rect.x < vis_end

        live_before = self._live_items
        live_idx = next((i for i, it in enumerate(live_before) if it.id == item_id), 0)
        was_selected = self._state.selected_clip_id == item_id

        use_two_phase = V15Motion.is_enabled() and is_visible_in_rail and (global_rect is not None)
        snapshot = self._capture_snapshot_for_item_id(item_id) if use_two_phase else None

        # Suppress close button & unmount live card immediately
        for vp in self._viewports:
            card = vp.mounted_cards.pop(item_id, None)
            if card is not None:
                card.set_suppress_close_for_motion(True)
                vp.rail_viewport.unmount_card(card)
        self._aggregating_ids.discard(item_id)
        self._particle_engine.cancel_field_tasks(item_id)

        if use_two_phase and global_rect is not None:
            # Phase 1: Lock exact layout footprint in a non-interactive reservation slot
            # so right-hand cards NEVER change X until all tail particles finish extinguishing!
            reservation = V15OrbitReservationSlot(
                item_id=item.id,
                item=item,
                width=self._state.card_width,
                gap=V15Tokens.Rail.GAP,
            )
            self._slots[slot_idx] = V15OrbitRailSlot.reserved(reservation)

            reg = V15ContentIdentityRegistry.shared()
            cat = reg.logical_category(item)
            swatch = V15Color.parse_any(item.effective_text) if cat == LogicalCategory.COLOR else None

            self._particle_engine.start_dissolve(
                item_id=item_id,
                category=cat,
                swatch_color=swatch,
                snapshot=snapshot,
                initial_frame=global_rect,
                particles_enabled=self._store.preferences.particles,
                glow_enabled=self._store.preferences.glow,
                anchor_provider=lambda iid=item_id: self._global_frame_for_slot_id(iid),
                on_particles_finished=lambda res=reservation: self._begin_reservation_reflow(res),
            )
        else:
            # Reduce Motion or offscreen item: remove slot immediately without waiting for particles
            self._slots.pop(slot_idx)

        # Advance logical selection & indices immediately (store transaction decoupled from visual hold)
        live_after = self._live_items
        if was_selected:
            self._state.selected_clip_id = (
                live_after[min(live_idx, len(live_after) - 1)].id if live_after else None
            )
        self._sync_mounted_card_slices(animated=False)
        self._update_all_card_states(animated=True)
        self._update_empty_labels()

        self._suppress_next_items_reconcile = True

        def _on_deleted() -> None:
            self._update_optical_dots(animated=False)
            self._show_toast("已移除剪贴板记录", show_undo=self._store.can_undo_delete)

        def _on_delete_err(exc: Exception) -> None:
            self._cancel_reservation_by_id(item_id)
            self._reconcile_slots_with_store(self._filtered_store_items())
            self._update_optical_dots(animated=False)
            self._show_toast(f"移除失败：{exc}", show_undo=False)

        self._store.delete_item(item_id, optimistic=True, on_success=_on_deleted, on_error=_on_delete_err)

    def _begin_reservation_reflow(self, reservation: V15OrbitReservationSlot) -> None:
        if not any(s.reservation is reservation for s in self._slots):
            return
        if reservation.is_reflowing:
            return
        reservation.is_reflowing = True

        start_w = reservation.width
        start_gap = reservation.gap

        def _on_update(progress: float) -> None:
            if not any(s.reservation is reservation for s in self._slots):
                return
            rem = max(0.0, 1.0 - progress)
            reservation.width = start_w * rem
            reservation.gap = start_gap * rem
            self._state.scroll_offset = self._clamped_scroll_offset(self._state.scroll_offset)
            self._sync_mounted_card_slices(animated=False)

        def _on_finish() -> None:
            self._slots = [s for s in self._slots if s.reservation is not reservation]
            self._state.scroll_offset = self._clamped_scroll_offset(self._state.scroll_offset)
            self._sync_mounted_card_slices(animated=False)
            self._update_all_card_states(animated=False)
            self._update_empty_labels()

        reservation.reflow_anim_id = self._particle_engine.start_value_animation(
            duration_s=V15Tokens.Particles.DISSOLVE_REFLOW_DURATION,
            curve=V15Tokens.Particles.DISSOLVE_REFLOW_CURVE,
            on_update=_on_update,
            on_finish=_on_finish,
        )

    def _cancel_reservation_by_id(self, item_id: str) -> None:
        idx = next((i for i, s in enumerate(self._slots) if s.reservation and s.reservation.item_id == item_id), -1)
        if idx < 0:
            return
        res = self._slots[idx].reservation
        if res is not None:
            self._particle_engine.cancel_field_tasks(res.item_id)
            self._particle_engine.cancel_value_animation(res.reflow_anim_id)
            res.reflow_anim_id = None
        self._slots.pop(idx)

    def _finalize_all_pending_reservations(self) -> None:
        removed = False
        for slot in self._slots:
            if slot.reservation is not None:
                self._particle_engine.cancel_field_tasks(slot.reservation.item_id)
                self._particle_engine.cancel_value_animation(slot.reservation.reflow_anim_id)
                slot.reservation.reflow_anim_id = None
                removed = True
        if removed:
            self._slots = [s for s in self._slots if not s.is_reservation]
            self._state.scroll_offset = self._clamped_scroll_offset(self._state.scroll_offset)

    # ------------------------------------------------------------------
    # Undo Restoration (§3.4, §17.2, A09, A50)
    # ------------------------------------------------------------------

    def undo_last_delete(self) -> None:
        pending_target_id = self._store.peek_last_undo_item_id()

        def _on_ok(restored: ClipboardItem) -> None:
            if pending_target_id and pending_target_id != restored.id:
                self._cancel_reservation_by_id(pending_target_id)
            self._show_toast("已恢复记录", show_undo=self._store.can_undo_delete)

        def _on_err(exc: Exception) -> None:
            self._show_toast(str(exc), show_undo=False)

        self._store.undo_last_delete(on_success=_on_ok, on_error=_on_err)

    def _handle_restored_item(self, restored: ClipboardItem) -> None:
        self._update_optical_dots(animated=True)
        if not self._state.visible:
            return

        cat = V15ContentIdentityRegistry.shared().logical_category(restored)
        belongs = (self._state.active_filter == LogicalCategory.ALL) or (cat == self._state.active_filter)
        if not belongs:
            if self._viewports:
                self._leftmost_viewport.optical_dots.pulse_category_dot(cat)
            self._suppress_next_items_reconcile = True
            return

        self._suppress_next_items_reconcile = True

        # Case 1: Undo during active dissolve or reflow -> reclaim reservation slot in place (A50)
        res_idx = next(
            (i for i, s in enumerate(self._slots) if s.reservation and s.reservation.item_id == restored.id),
            -1,
        )
        if res_idx >= 0 and self._slots[res_idx].reservation is not None:
            res = self._slots[res_idx].reservation
            assert res is not None
            self._particle_engine.cancel_field_tasks(res.item_id)
            self._particle_engine.cancel_value_animation(res.reflow_anim_id)
            res.reflow_anim_id = None
            self._slots[res_idx] = V15OrbitRailSlot.live(restored)
            self._state.selected_clip_id = restored.id
            self._sync_mounted_card_slices(animated=False)
            self._update_all_card_states(animated=True)
            self._update_empty_labels()
            self._start_capture_aggregation_if_visible(restored)
            self._scroll_card_into_view(restored.id, animated=True)
            return

        # Case 2: Already finalized -> reinsert at original logical sequence position
        old_global_x = self._capture_live_slot_global_x_map()
        filtered = self._filtered_store_items()
        desired_live_idx = next((i for i, it in enumerate(filtered) if it.id == restored.id), 0)

        if not any(s.item_id == restored.id for s in self._slots):
            ins_idx = self._slot_index_for_live_index(desired_live_idx)
            self._slots.insert(ins_idx, V15OrbitRailSlot.live(restored))

        self._state.selected_clip_id = restored.id
        self._sync_mounted_card_slices(animated=False)
        self._update_all_card_states(animated=True)
        self._update_empty_labels()
        if V15Motion.is_enabled():
            self._animate_horizontal_shift_from(old_global_x, excluding_ids={restored.id})
        self._scroll_card_into_view(restored.id, animated=True)
        self._start_capture_aggregation_if_visible(restored)

    # ------------------------------------------------------------------
    # Category Switching & Optical Dots (§3.2, A05, A06, A20–A23)
    # ------------------------------------------------------------------

    def _filtered_store_items(self, category: Optional[LogicalCategory] = None) -> list[ClipboardItem]:
        target = category or self._state.active_filter
        if target == LogicalCategory.ALL:
            return list(self._store.items)
        reg = V15ContentIdentityRegistry.shared()
        return [it for it in self._store.items if reg.logical_category(it) == target]

    def _category_counts(self) -> dict[LogicalCategory, int]:
        counts: dict[LogicalCategory, int] = {LogicalCategory.ALL: len(self._store.items)}
        reg = V15ContentIdentityRegistry.shared()
        for it in self._store.items:
            cat = reg.logical_category(it)
            counts[cat] = counts.get(cat, 0) + 1
        return counts

    def _update_optical_dots(self, animated: bool) -> None:
        if not self._viewports:
            return
        self._leftmost_viewport.optical_dots.update_state(
            active=self._state.active_filter,
            counts=self._category_counts(),
            animated=animated,
        )

    def select_category(self, next_cat: LogicalCategory) -> None:
        if next_cat == self._state.active_filter:
            return
        all_cats = list(LogicalCategory)
        prev_idx = all_cats.index(self._state.active_filter)
        next_idx = all_cats.index(next_cat)
        moving_down = next_idx > prev_idx

        self._cancel_scroll_animation()
        self._finalize_all_pending_reservations()
        self._particle_engine.stop_all()
        self._play_category_exit_slide(moving_down)

        self._state.remember_scroll_offset(self._state.scroll_offset, self._state.active_filter)
        self._state.active_filter = next_cat
        self._clear_transient_interactions(preserve_dots_focus=(self._keyboard_focus.kind == _KeyboardFocusKind.DOTS))

        self._slots = [V15OrbitRailSlot.live(it) for it in self._filtered_store_items(next_cat)]
        self._reconcile_selection()
        self._state.scroll_offset = self._clamped_scroll_offset(self._state.saved_scroll_offset(next_cat))

        self._sync_mounted_card_slices(animated=False)
        self._update_all_card_states(animated=False)
        self._update_empty_labels()
        self._update_optical_dots(animated=True)

        if self._state.selected_clip_id:
            self._scroll_card_into_view(self._state.selected_clip_id, animated=False)
        for vp in self._viewports:
            vp.rail_viewport.play_category_enter_slide(moving_down)

    def _play_category_exit_slide(self, moving_down: bool) -> None:
        if not V15Motion.is_enabled():
            return
        for vp in self._viewports:
            origin_x = V15Tokens.Rail.LEFT_SHIFT_FOR_DOTS if vp.descriptor.shows_optical_dots else 0.0
            vp.category_ghost.play_exit_from(vp.rail_viewport, origin_x, moving_down)

    # ------------------------------------------------------------------
    # Multi-Display Viewport Construction & Monitor Hot-Plug (§4, A01–A04)
    # ------------------------------------------------------------------

    def _connect_monitor_hotplug(self) -> None:
        display = Gdk.Display.get_default()
        if display is None:
            return
        try:
            monitors = display.get_monitors()
            if monitors is not None:
                self._monitors_model = monitors
                self._monitors_signal_id = monitors.connect("items-changed", self._on_monitors_changed)
        except Exception:
            self._monitors_model = None
            self._monitors_signal_id = 0

    def _disconnect_monitor_hotplug(self) -> None:
        if self._monitors_model is not None and self._monitors_signal_id:
            try:
                self._monitors_model.disconnect(self._monitors_signal_id)
            except Exception:
                pass
        self._monitors_model = None
        self._monitors_signal_id = 0

    def _on_monitors_changed(self, _model: object, _pos: int, _removed: int, _added: int) -> None:
        self._handle_display_topology_changed()

    def _rebuild_viewports(self, is_showing: bool) -> None:
        descriptors, report = self._platform.compute_topology_and_report(log_degradation=True)
        self._capability_report = report

        existing_by_id = {vp.descriptor.id: vp for vp in self._viewports}
        next_list: list[V15OrbitViewport] = []

        for desc in descriptors:
            reused = existing_by_id.pop(desc.id, None)
            if reused is not None:
                reused.apply_descriptor(desc)
                vp = reused
            else:
                vp = V15OrbitViewport(desc, self._app, self._platform)
                self._wire_viewport(vp)
                vp.particles_overlay.attach_engine(self._particle_engine)
            next_list.append(vp)

        for obsolete in existing_by_id.values():
            obsolete.teardown()

        self._viewports = next_list
        self._state.update_metrics(descriptors)

        for vp in self._viewports:
            vp.particles_overlay.attach_engine(self._particle_engine)
            if is_showing:
                self._platform.apply_window_geometry(vp.window, vp.descriptor)

    def _handle_display_topology_changed(self) -> None:
        self._state.topology_revision += 1
        self._state.animation_epoch += 1
        self._cancel_scroll_animation()
        self._finalize_all_pending_reservations()
        self._particle_engine.stop_all()

        was_visible = self._state.visible
        self._rebuild_viewports(is_showing=was_visible)
        self._apply_theme_to_all_viewports()
        self._state.scroll_offset = self._clamped_scroll_offset(self._state.scroll_offset)

        if was_visible:
            for vp in self._viewports:
                vp.slide_host.set_immediate(0.0, 1.0)
                vp.window.set_visible(True)
                vp.window.present()
                self._platform.apply_window_geometry(vp.window, vp.descriptor)
            self._sync_mounted_card_slices(animated=False)
            self._update_all_card_states(animated=False)
            self._update_empty_labels()
            self._update_optical_dots(animated=False)

    def _wire_viewport(self, vp: V15OrbitViewport) -> None:
        key_ctrl = Gtk.EventControllerKey.new()
        key_ctrl.set_propagation_phase(Gtk.PropagationPhase.CAPTURE)
        key_ctrl.connect("key-pressed", self._on_key_pressed)
        vp.window.add_controller(key_ctrl)

        vp.window.connect("notify::is-active", self._on_viewport_active_changed, vp)

        # Register context-menu Gio actions on each viewport window
        group = Gio.SimpleActionGroup.new()
        for name, cb in (
            ("paste", lambda _a, p: self._paste_and_dismiss(p.get_string())),
            ("preview", lambda _a, p: self._open_quick_look(p.get_string())),
            ("pin", lambda _a, p: self._store.toggle_pin(p.get_string())),
            ("open-app", lambda _a, p: self._open_workspace_preserving_selection(p.get_string())),
            ("remove", lambda _a, p: self.remove_card(p.get_string())),
        ):
            act = Gio.SimpleAction.new(name, GLib.VariantType.new("s"))
            act.connect("activate", cb)
            group.add_action(act)
        vp.window.insert_action_group("v15orbit", group)

        vp.toast_view.on_undo = self.undo_last_delete
        vp.optical_dots.on_select_category = self.select_category
        vp.rail_viewport.on_shift_wheel = self._on_rail_shift_wheel
        vp.rail_viewport.on_scroll_delta = self._scroll_by_delta
        vp.rail_viewport.on_drag_pan_began = self._on_drag_pan_began
        vp.rail_viewport.on_drag_pan_moved = lambda nxt: self._set_global_scroll_offset(nxt, animated=False)
        vp.rail_viewport.on_pointer_moved_x = lambda local_x, v=vp: self._on_viewport_pointer_moved_x(v, local_x)

    def _on_rail_shift_wheel(self, dx: float, dy: float, unit: Optional[object]) -> None:
        if self._viewports:
            self._leftmost_viewport.optical_dots.handle_type_wheel(dx, dy, unit)

    def _on_drag_pan_began(self) -> float:
        self._cancel_scroll_animation()
        return self._state.scroll_offset

    @staticmethod
    def _on_viewport_pointer_moved_x(vp: V15OrbitViewport, local_x: float) -> None:
        offset = V15Tokens.Rail.LEFT_SHIFT_FOR_DOTS if vp.descriptor.shows_optical_dots else 0.0
        vp.backdrop_view.update_pointer_x(offset + local_x)

    def _on_viewport_active_changed(self, window: Gtk.Window, _pspec: object, vp: V15OrbitViewport) -> None:
        if not self._state.visible:
            return
        if window.is_active():
            vp.was_active_since_show = True
            self._cancel_focus_loss_timer()
            return
        # Only dismiss on genuine True -> False focus transition (safe in WM-less Xvfb)
        if not vp.was_active_since_show:
            return
        self._cancel_focus_loss_timer()
        self._focus_loss_timer_id = GLib.timeout_add(120, self._check_focus_loss_dismiss)

    def _cancel_focus_loss_timer(self) -> None:
        if self._focus_loss_timer_id:
            GLib.source_remove(self._focus_loss_timer_id)
            self._focus_loss_timer_id = 0

    def _check_focus_loss_dismiss(self) -> bool:
        self._focus_loss_timer_id = 0
        if not self._state.visible or self._is_context_menu_open:
            return False
        preview = V15QuickLookWindow.peek_shared()
        if preview is not None and (preview.is_preview_visible or preview.is_active()):
            return False
        if any(vp.window.get_visible() and vp.window.is_active() for vp in self._viewports):
            return False
        self.hide_rail(restore_focus=False)
        return False

    def _apply_theme_to_all_viewports(self) -> None:
        is_dark = V15Motion.is_dark_theme()
        particles = self._store.preferences.particles
        glow = self._store.preferences.glow
        live_idx_map = {it.id: i for i, it in enumerate(self._live_items)}
        for vp in self._viewports:
            vp.apply_appearance(
                is_dark=is_dark,
                particles_enabled=particles,
                glow_enabled=glow,
                is_visible=self._state.visible,
            )
            for item_id, card in vp.mounted_cards.items():
                idx = live_idx_map.get(item_id, 0)
                card.update(card.item, slot_index=idx, is_dark=is_dark, glow_enabled=glow)

    # ------------------------------------------------------------------
    # Global Rail Geometry, Virtualization & Scroll Sync (A01–A03, A17)
    # ------------------------------------------------------------------

    def _compute_global_slot_geometry(self) -> tuple[list[V15Rect], float]:
        frames: list[V15Rect] = []
        cursor_x = V15Tokens.Rail.PADDING_LEFT
        y = self._state.card_origin_y
        count = len(self._slots)

        for idx, slot in enumerate(self._slots):
            if slot.reservation is not None:
                w = slot.reservation.width
                g = slot.reservation.gap if idx < count - 1 else 0.0
            else:
                w = self._state.card_width
                g = V15Tokens.Rail.GAP if idx < count - 1 else 0.0
            frames.append(V15Rect(x=cursor_x, y=y, width=w, height=self._state.card_height))
            cursor_x += w + g

        total_span = cursor_x + V15Tokens.Rail.PADDING_RIGHT
        return frames, total_span

    def _global_frame_for_slot_id(self, item_id: str) -> Optional[V15Rect]:
        idx = next((i for i, s in enumerate(self._slots) if s.item_id == item_id), -1)
        if idx < 0:
            return None
        frames, _ = self._compute_global_slot_geometry()
        if idx >= len(frames):
            return None
        raw = frames[idx]
        return V15Rect(
            x=raw.x - self._state.scroll_offset,
            y=raw.y,
            width=raw.width,
            height=raw.height,
        )

    def _max_scroll_offset(self, total_span: Optional[float] = None) -> float:
        span = total_span if total_span is not None else self._compute_global_slot_geometry()[1]
        return max(0.0, span - self._total_viewport_rail_span)

    def _clamped_scroll_offset(self, proposed: float, total_span: Optional[float] = None) -> float:
        return max(0.0, min(self._max_scroll_offset(total_span), float(proposed)))

    def _scroll_by_delta(self, delta: float) -> None:
        self._cancel_scroll_animation()
        self._set_global_scroll_offset(self._state.scroll_offset + delta, animated=False)

    def _set_global_scroll_offset(self, target: float, animated: bool) -> None:
        clamped = self._clamped_scroll_offset(target)
        if not animated or not V15Motion.is_enabled() or abs(clamped - self._state.scroll_offset) < 0.5:
            self._state.scroll_offset = clamped
            self._sync_mounted_card_slices(animated=False)
            return
        self._cancel_scroll_animation()
        start = self._state.scroll_offset

        def _on_update(p: float) -> None:
            self._state.scroll_offset = start + (clamped - start) * p
            self._sync_mounted_card_slices(animated=False)

        def _on_finish() -> None:
            self._state.scroll_offset = clamped
            self._scroll_anim_id = None
            self._sync_mounted_card_slices(animated=False)

        self._scroll_anim_id = self._particle_engine.start_value_animation(
            duration_s=0.28,
            curve=V15CubicBezier(0.18, 0.85, 0.25, 1.00),
            on_update=_on_update,
            on_finish=_on_finish,
        )

    def _cancel_scroll_animation(self) -> None:
        self._particle_engine.cancel_value_animation(self._scroll_anim_id)
        self._scroll_anim_id = None

    def _scroll_card_into_view(self, item_id: str, animated: bool) -> None:
        idx = next((i for i, s in enumerate(self._slots) if s.item_id == item_id), -1)
        if idx < 0:
            return
        frames, total_span = self._compute_global_slot_geometry()
        if idx >= len(frames):
            return
        rect = frames[idx]
        vis_left = self._state.scroll_offset
        vis_right = vis_left + self._total_viewport_rail_span

        target = self._state.scroll_offset
        if rect.x < vis_left + 18.0:
            target = rect.x - V15Tokens.Rail.PADDING_RIGHT
        elif rect.max_x > vis_right - 18.0:
            target = rect.max_x - self._total_viewport_rail_span + V15Tokens.Rail.PADDING_RIGHT
        else:
            return
        self._set_global_scroll_offset(self._clamped_scroll_offset(target, total_span), animated=animated)

    def _sync_mounted_card_slices(self, animated: bool) -> None:
        """Mounts ONLY live card slices intersecting each display's `rail_range` (+ 1-card buffer)."""
        frames, total_span = self._compute_global_slot_geometry()
        self._state.scroll_offset = self._clamped_scroll_offset(self._state.scroll_offset, total_span)

        is_dark = V15Motion.is_dark_theme()
        glow = self._store.preferences.glow
        margin = self._state.card_width + V15Tokens.Rail.GAP
        card_w = int(round(self._state.card_width))
        card_h = int(round(self._state.card_height))

        live_index_by_id: dict[str, int] = {}
        live_counter = 0
        for slot in self._slots:
            if slot.is_live and slot.item is not None:
                live_index_by_id[slot.item.id] = live_counter
                live_counter += 1

        for vp in self._viewports:
            r_low = vp.descriptor.rail_range_lower
            r_high = vp.descriptor.rail_range_upper
            active_ids: set[str] = set()

            for idx, slot in enumerate(self._slots):
                if not slot.is_live or slot.item is None or idx >= len(frames):
                    continue
                item = slot.item
                g_rect = frames[idx]
                scrolled_min_x = g_rect.x - self._state.scroll_offset
                scrolled_max_x = g_rect.max_x - self._state.scroll_offset

                if scrolled_max_x < r_low - margin or scrolled_min_x > r_high + margin:
                    continue

                local_x = scrolled_min_x - r_low
                local_y = g_rect.y
                live_idx = live_index_by_id.get(item.id, 0)
                active_ids.add(item.id)

                existing = vp.mounted_cards.get(item.id)
                if existing is not None:
                    existing.set_dimensions(card_w, card_h)
                    vp.rail_viewport.mount_card(existing, local_x, local_y)
                    existing.update(item, slot_index=live_idx, is_dark=is_dark, glow_enabled=glow)
                    existing.set_opacity(0.0 if item.id in self._aggregating_ids else 1.0)
                else:
                    card = V15OrbitCardItem(
                        item=item,
                        card_w=card_w,
                        card_h=card_h,
                        on_hover_changed=self._handle_card_hover_changed,
                        on_paste_requested=self._paste_and_dismiss,
                        on_remove_requested=self.remove_card,
                        on_context_menu_requested=self._present_context_menu,
                    )
                    card.update(item, slot_index=live_idx, is_dark=is_dark, glow_enabled=glow)
                    card.set_opacity(0.0 if item.id in self._aggregating_ids else 1.0)
                    vp.rail_viewport.mount_card(card, local_x, local_y)
                    vp.mounted_cards[item.id] = card

            # Recycle off-screen slices for virtualization (A17)
            stale_ids = [cid for cid in vp.mounted_cards.keys() if cid not in active_ids]
            for stale in stale_ids:
                card = vp.mounted_cards.pop(stale)
                vp.rail_viewport.unmount_card(card)

        self._update_all_card_states(animated=animated)

    def _update_all_card_states(self, animated: bool) -> None:
        live = self._live_items
        idx_map = {it.id: i for i, it in enumerate(live)}
        sel_idx = idx_map.get(self._state.selected_clip_id) if self._state.selected_clip_id else None

        for vp in self._viewports:
            for item_id, card in vp.mounted_cards.items():
                idx = idx_map.get(item_id)
                is_selected = item_id == self._state.selected_clip_id
                is_near = (sel_idx is not None and idx is not None and abs(idx - sel_idx) == 1)
                is_hovered = item_id == self._hovered_card_id
                is_key_card = (
                    self._keyboard_focus.kind == _KeyboardFocusKind.CARD
                    and self._keyboard_focus.item_id == item_id
                )
                is_key_close = (
                    self._keyboard_focus.kind == _KeyboardFocusKind.CLOSE
                    and self._keyboard_focus.item_id == item_id
                )
                card.set_interaction_state(
                    selected=is_selected,
                    near=is_near,
                    hovered=is_hovered,
                    keyboard_card_focused=is_key_card,
                    keyboard_close_focused=is_key_close,
                    animated=animated,
                )

    def _handle_card_hover_changed(self, item_id: str, entered: bool) -> None:
        if entered:
            self._cancel_hover_clear_timer()
            if self._hovered_card_id != item_id:
                self._hovered_card_id = item_id
                # HTML line 272: hovering a card smoothly aligns selection focus to hovered card
                if self._state.selected_clip_id != item_id:
                    self._state.selected_clip_id = item_id
                self._update_all_card_states(animated=True)
        elif self._hovered_card_id == item_id:
            # 36ms bezel-crossing coalescing prevents flicker when pointer crosses a display seam
            self._cancel_hover_clear_timer()

            def _clear(expected: str = item_id) -> bool:
                self._hover_clear_timer_id = 0
                if self._hovered_card_id == expected:
                    self._hovered_card_id = None
                    self._update_all_card_states(animated=True)
                return False

            self._hover_clear_timer_id = GLib.timeout_add(36, _clear)

    def _cancel_hover_clear_timer(self) -> None:
        if self._hover_clear_timer_id:
            GLib.source_remove(self._hover_clear_timer_id)
            self._hover_clear_timer_id = 0

    def _reconcile_slots_with_store(self, store_items: list[ClipboardItem]) -> None:
        reservation_by_id = {
            s.reservation.item_id: s.reservation for s in self._slots if s.reservation is not None
        }
        pending_reservations = [
            (idx, s.reservation) for idx, s in enumerate(self._slots) if s.reservation is not None
        ]
        filtered_store = [it for it in store_items if it.id not in reservation_by_id]

        next_slots: list[V15OrbitRailSlot] = [V15OrbitRailSlot.live(it) for it in filtered_store]
        for orig_idx, res in pending_reservations:
            target = max(0, min(len(next_slots), orig_idx))
            next_slots.insert(target, V15OrbitRailSlot.reserved(res))

        self._slots = next_slots
        self._reconcile_selection()
        self._sync_mounted_card_slices(animated=False)
        self._update_empty_labels()

    def _reconcile_selection(self) -> None:
        live = self._live_items
        if self._state.selected_clip_id and any(it.id == self._state.selected_clip_id for it in live):
            return
        self._state.selected_clip_id = live[0].id if live else None

    def _update_empty_labels(self) -> None:
        # Show empty state only when the list is genuinely empty (never during the initial fetch).
        settled = self._store.has_loaded_initial_items or (not self._store.is_configured)
        is_empty = (len(self._slots) == 0) and settled
        primary = self._primary_viewport if self._viewports else None
        for vp in self._viewports:
            vp.rail_viewport.empty_label.set_visible(is_empty and vp is primary)

    def _animate_cards_arrival_stagger(self) -> None:
        if not V15Motion.is_enabled():
            return
        live_idx_map = {it.id: i for i, it in enumerate(self._live_items)}
        for vp in self._viewports:
            for item_id, card in vp.mounted_cards.items():
                idx = live_idx_map.get(item_id)
                if idx is not None:
                    vp.rail_viewport.animate_card_arrival(card, idx)

    def _capture_live_slot_global_x_map(self) -> dict[str, float]:
        frames, _ = self._compute_global_slot_geometry()
        mapping: dict[str, float] = {}
        for idx, slot in enumerate(self._slots):
            if slot.is_live and slot.item is not None and idx < len(frames):
                mapping[slot.item.id] = frames[idx].x - self._state.scroll_offset
        return mapping

    def _animate_horizontal_shift_from(self, old_global_x: dict[str, float], excluding_ids: set[str]) -> None:
        frames, _ = self._compute_global_slot_geometry()
        new_global_x: dict[str, float] = {}
        for idx, slot in enumerate(self._slots):
            if slot.is_live and slot.item is not None and idx < len(frames):
                new_global_x[slot.item.id] = frames[idx].x - self._state.scroll_offset

        for vp in self._viewports:
            for item_id, card in vp.mounted_cards.items():
                if item_id in excluding_ids:
                    continue
                prev_x = old_global_x.get(item_id)
                next_x = new_global_x.get(item_id)
                if prev_x is None or next_x is None:
                    continue
                dx = prev_x - next_x
                if abs(dx) > 0.5:
                    vp.rail_viewport.animate_card_shift_x(card, dx)

    def _capture_snapshot_for_item_id(
        self,
        item_id: str,
        *,
        temporarily_opaque: bool = False,
    ) -> Optional[V15CardSnapshot]:
        for vp in self._viewports:
            card = vp.mounted_cards.get(item_id)
            if card is None:
                continue
            prev_op = card.get_opacity()
            if temporarily_opaque and prev_op < 0.99:
                card.set_opacity(1.0)
            try:
                snap = card.capture_snapshot()
            finally:
                if temporarily_opaque and prev_op < 0.99:
                    card.set_opacity(prev_op)
            if snap is not None:
                return snap
        return None

    def _set_mounted_card_opacity(self, item_id: str, opacity: float) -> None:
        for vp in self._viewports:
            card = vp.mounted_cards.get(item_id)
            if card is not None:
                card.set_opacity(opacity)

    def _slot_index_for_live_index(self, desired_live_idx: int) -> int:
        seen = 0
        for idx, slot in enumerate(self._slots):
            if seen >= desired_live_idx:
                return idx
            if slot.is_live:
                seen += 1
        return len(self._slots)

    def _clear_transient_interactions(self, preserve_dots_focus: bool = False) -> None:
        self._cancel_hover_clear_timer()
        self._hovered_card_id = None
        if not preserve_dots_focus:
            self._keyboard_focus = _KeyboardFocusTarget()
            if self._viewports:
                self._leftmost_viewport.optical_dots.clear_keyboard_focus()

    # ------------------------------------------------------------------
    # Paste, Toast & Native GTK4 Context Menu
    # ------------------------------------------------------------------

    def _paste_and_dismiss(self, item_id: str) -> None:
        self._state.selected_clip_id = item_id
        for vp in self._viewports:
            card = vp.mounted_cards.get(item_id)
            if card is not None:
                card.play_paste_confirmation()

        def _on_ok() -> None:
            self.hide_rail(restore_focus=True)

        def _on_err(exc: Exception) -> None:
            for vp in self._viewports:
                card = vp.mounted_cards.get(item_id)
                if card is not None:
                    card.reset_paste_confirmation()
            self._sync_mounted_card_slices(animated=False)
            self._show_toast(f"复制失败：{exc}", show_undo=False)

        self._store.copy_to_os_clipboard(item_id, on_success=_on_ok, on_error=_on_err)

    def _show_toast(self, message: str, show_undo: bool) -> None:
        if not self._viewports:
            return
        target = self._primary_viewport
        pointer_xy = self._platform.query_pointer_xy()
        if pointer_xy is not None:
            px, py = pointer_xy
            hit = next(
                (
                    vp
                    for vp in self._viewports
                    if (
                        vp.descriptor.screen_x <= px < vp.descriptor.screen_x + vp.descriptor.screen_width
                        and vp.descriptor.screen_y <= py < vp.descriptor.screen_y + vp.descriptor.screen_height
                    )
                ),
                None,
            )
            if hit is not None:
                target = hit
        for vp in self._viewports:
            if vp is not target:
                vp.toast_view.dismiss(immediate=True)
        target.toast_view.show_message(message, show_undo=show_undo)

    def _dismiss_active_popover(self) -> None:
        pop = self._active_popover
        self._active_popover = None
        self._is_context_menu_open = False
        if pop is not None:
            try:
                pop.popdown()
                pop.unparent()
            except Exception:
                pass

    def _present_context_menu(self, item_id: str, anchor: Gtk.Widget, x: float, y: float) -> None:
        self._dismiss_active_popover()
        self._state.selected_clip_id = item_id
        self._update_all_card_states(animated=False)

        item = next((it for it in self._store.items if it.id == item_id), None)
        is_pinned = bool(item.pinned) if item is not None else False

        menu = Gio.Menu.new()
        s1 = Gio.Menu.new()
        s1.append("复制到剪贴板 (↵)", f"v15orbit.paste('{item_id}')")
        s1.append("完整预览 (Space)", f"v15orbit.preview('{item_id}')")
        s1.append("取消固定" if is_pinned else "固定记录", f"v15orbit.pin('{item_id}')")
        s1.append("在管理窗口查看 (Alt+↵)", f"v15orbit.open-app('{item_id}')")
        menu.append_section(None, s1)

        s2 = Gio.Menu.new()
        s2.append("移除记录 (Del)", f"v15orbit.remove('{item_id}')")
        menu.append_section(None, s2)

        pop = Gtk.PopoverMenu.new_from_model(menu)
        pop.set_parent(anchor)
        pop.set_has_arrow(False)
        rect = Gdk.Rectangle()
        rect.x = int(round(x))
        rect.y = int(round(y))
        rect.width = 1
        rect.height = 1
        pop.set_pointing_to(rect)

        def _on_closed(p: Gtk.PopoverMenu) -> None:
            if self._active_popover is p:
                self._active_popover = None
            self._is_context_menu_open = False
            GLib.idle_add(lambda: (p.unparent(), False)[1] if p.get_parent() is not None else False)

        pop.connect("closed", _on_closed)
        self._active_popover = pop
        self._is_context_menu_open = True
        pop.popup()

    def _open_quick_look(self, item_id: str) -> None:
        queue = self._filtered_store_items()
        if not queue:
            return
        self._cancel_focus_loss_timer()
        preview = V15QuickLookWindow.shared(self._app)
        restore_vp = self._primary_viewport if self._viewports else None

        def _restore_orbit_focus() -> None:
            if not self._state.visible:
                return
            self._cancel_focus_loss_timer()
            target_vp = (
                restore_vp
                if (restore_vp is not None and restore_vp in self._viewports)
                else (self._primary_viewport if self._viewports else None)
            )
            if target_vp is not None and target_vp.window.get_visible():
                try:
                    target_vp.window.present()
                except Exception:
                    pass

        def _on_orbit_paste_ok(pasted_id: str) -> None:
            self._state.selected_clip_id = pasted_id
            self.hide_rail(restore_focus=True)

        preview.open_clipboard_items(
            queue,
            initial_id=item_id,
            source=V15QuickLookSource.ORBIT,
            owner_window=None,
            on_toast=lambda msg: self._show_toast(msg, show_undo=False),
            on_orbit_paste_succeeded=_on_orbit_paste_ok,
            on_dismiss_restore_focus=_restore_orbit_focus,
        )

    def _open_workspace_preserving_selection(self, item_id: Optional[str]) -> None:
        self.hide_rail(restore_focus=False)
        if self.on_open_workspace_with_selection is not None:
            self.on_open_workspace_with_selection(item_id)
        elif self.on_open_workspace is not None:
            self.on_open_workspace()

    # ------------------------------------------------------------------
    # Full README §3.3 Keyboard Map & Accessibility Traversal
    # ------------------------------------------------------------------

    def _handle_escape_chain(self) -> None:
        if self._is_context_menu_open:
            self._dismiss_active_popover()
            return
        preview = V15QuickLookWindow.peek_shared()
        if preview is not None and preview.is_preview_visible:
            preview.close_animated(restore_source_focus=True)
            return
        self.hide_rail(restore_focus=True)

    def _on_key_pressed(
        self,
        _ctrl: Gtk.EventControllerKey,
        keyval: int,
        _keycode: int,
        state: Gdk.ModifierType,
    ) -> bool:
        ctrl = bool(state & Gdk.ModifierType.CONTROL_MASK)
        alt = bool(state & Gdk.ModifierType.ALT_MASK)
        shift = bool(state & Gdk.ModifierType.SHIFT_MASK)
        super_mod = bool(state & (Gdk.ModifierType.SUPER_MASK | Gdk.ModifierType.META_MASK))

        # Alt+V (or Ctrl+Alt+V) toggles Orbit off cleanly
        if alt and not super_mod and keyval in (Gdk.KEY_v, Gdk.KEY_V):
            self.hide_rail(restore_focus=True)
            return True

        # Ctrl+Z Undo (§3.3, A09, A50)
        if ctrl and not alt and not super_mod and keyval in (Gdk.KEY_z, Gdk.KEY_Z):
            if self._store.can_undo_delete:
                self.undo_last_delete()
            return True

        # Alt+Enter opens App Management Window preserving selection (§3.3, A21)
        if alt and not ctrl and not super_mod and keyval in (Gdk.KEY_Return, Gdk.KEY_KP_Enter):
            self._open_workspace_preserving_selection(self._state.selected_clip_id)
            return True

        if ctrl or alt or super_mod:
            return False

        dots = self._leftmost_viewport.optical_dots if self._viewports else None

        if keyval == Gdk.KEY_Escape:
            self._handle_escape_chain()
            return True

        if keyval in (Gdk.KEY_Tab, Gdk.KEY_ISO_Left_Tab):
            self._cycle_keyboard_focus(reverse=(shift or keyval == Gdk.KEY_ISO_Left_Tab))
            return True

        if keyval == Gdk.KEY_Up:
            if dots is not None:
                if self._keyboard_focus.kind == _KeyboardFocusKind.DOTS:
                    dots.move_keyboard_focus(-1)
                else:
                    dots.step_category(-1)
            return True

        if keyval == Gdk.KEY_Down:
            if dots is not None:
                if self._keyboard_focus.kind == _KeyboardFocusKind.DOTS:
                    dots.move_keyboard_focus(1)
                else:
                    dots.step_category(1)
            return True

        if keyval == Gdk.KEY_Left:
            self._step_card_selection(-1)
            return True

        if keyval == Gdk.KEY_Right:
            self._step_card_selection(1)
            return True

        if keyval == Gdk.KEY_Home:
            live = self._live_items
            if live:
                self._select_card_by_keyboard(live[0].id)
            return True

        if keyval == Gdk.KEY_End:
            live = self._live_items
            if live:
                self._select_card_by_keyboard(live[-1].id)
            return True

        if keyval in (Gdk.KEY_Return, Gdk.KEY_KP_Enter):
            kf = self._keyboard_focus
            if kf.kind == _KeyboardFocusKind.DOTS and dots is not None:
                dots.activate_focused_dot()
            elif kf.kind == _KeyboardFocusKind.CLOSE and kf.item_id:
                self.remove_card(kf.item_id)
            elif kf.kind == _KeyboardFocusKind.CARD and kf.item_id:
                self._paste_and_dismiss(kf.item_id)
            elif self._state.selected_clip_id:
                self._paste_and_dismiss(self._state.selected_clip_id)
            return True

        if keyval == Gdk.KEY_space:
            kf = self._keyboard_focus
            if kf.kind == _KeyboardFocusKind.DOTS and dots is not None:
                dots.activate_focused_dot()
                return True
            if kf.kind == _KeyboardFocusKind.CLOSE and kf.item_id:
                self.remove_card(kf.item_id)
                return True
            target_id = kf.item_id if kf.kind == _KeyboardFocusKind.CARD else self._state.selected_clip_id
            if target_id:
                self._open_quick_look(target_id)
                return True
            return False

        if keyval in (Gdk.KEY_Delete, Gdk.KEY_BackSpace):
            if self._keyboard_focus.kind == _KeyboardFocusKind.DOTS:
                return True
            if self._state.selected_clip_id:
                self.remove_card(self._state.selected_clip_id)
            return True

        # 1–9 quick paste for first 9 cards in active category (§3.3)
        if self._keyboard_focus.kind != _KeyboardFocusKind.DOTS:
            digit: Optional[int] = None
            if Gdk.KEY_1 <= keyval <= Gdk.KEY_9:
                digit = keyval - Gdk.KEY_0
            elif Gdk.KEY_KP_1 <= keyval <= Gdk.KEY_KP_9:
                digit = keyval - Gdk.KEY_KP_0
            if digit is not None:
                live = self._live_items
                if 1 <= digit <= len(live):
                    target = live[digit - 1]
                    self._state.selected_clip_id = target.id
                    self._scroll_card_into_view(target.id, animated=True)
                    self._paste_and_dismiss(target.id)
                    return True

        return False

    def _cycle_keyboard_focus(self, reverse: bool) -> None:
        dots = self._leftmost_viewport.optical_dots if self._viewports else None
        live = self._live_items
        current_id = self._state.selected_clip_id or (live[0].id if live else None)
        kf = self._keyboard_focus

        if kf.kind == _KeyboardFocusKind.NONE:
            if reverse and dots is not None:
                dots.focus_active_dot()
                self._keyboard_focus = _KeyboardFocusTarget(_KeyboardFocusKind.DOTS)
            elif current_id:
                if dots is not None:
                    dots.clear_keyboard_focus()
                self._keyboard_focus = _KeyboardFocusTarget(_KeyboardFocusKind.CARD, current_id)
                self._scroll_card_into_view(current_id, animated=True)
            elif dots is not None:
                dots.focus_active_dot()
                self._keyboard_focus = _KeyboardFocusTarget(_KeyboardFocusKind.DOTS)

        elif kf.kind == _KeyboardFocusKind.CARD:
            if reverse and dots is not None:
                dots.focus_active_dot()
                self._keyboard_focus = _KeyboardFocusTarget(_KeyboardFocusKind.DOTS)
            else:
                if dots is not None:
                    dots.clear_keyboard_focus()
                self._keyboard_focus = _KeyboardFocusTarget(_KeyboardFocusKind.CLOSE, kf.item_id)

        elif kf.kind == _KeyboardFocusKind.CLOSE:
            if reverse:
                if dots is not None:
                    dots.clear_keyboard_focus()
                self._keyboard_focus = _KeyboardFocusTarget(_KeyboardFocusKind.CARD, kf.item_id)
            elif dots is not None:
                dots.focus_active_dot()
                self._keyboard_focus = _KeyboardFocusTarget(_KeyboardFocusKind.DOTS)

        elif kf.kind == _KeyboardFocusKind.DOTS:
            if dots is not None:
                dots.clear_keyboard_focus()
            if current_id:
                next_kind = _KeyboardFocusKind.CLOSE if reverse else _KeyboardFocusKind.CARD
                self._keyboard_focus = _KeyboardFocusTarget(next_kind, current_id)
                self._scroll_card_into_view(current_id, animated=True)
            else:
                self._keyboard_focus = _KeyboardFocusTarget()

        self._update_all_card_states(animated=True)

    def _step_card_selection(self, delta: int) -> None:
        live = self._live_items
        if not live:
            return
        idx = next((i for i, it in enumerate(live) if it.id == self._state.selected_clip_id), 0)
        nxt = max(0, min(len(live) - 1, idx + delta))
        self._select_card_by_keyboard(live[nxt].id)

    def _select_card_by_keyboard(self, item_id: str) -> None:
        if self._viewports:
            self._leftmost_viewport.optical_dots.clear_keyboard_focus()
        self._state.selected_clip_id = item_id
        self._keyboard_focus = _KeyboardFocusTarget(_KeyboardFocusKind.CARD, item_id)
        self._scroll_card_into_view(item_id, animated=True)
        self._update_all_card_states(animated=True)
