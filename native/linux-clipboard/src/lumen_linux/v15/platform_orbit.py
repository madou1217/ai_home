"""Linux multi-screen Orbit topology, Wayland layer-shell / X11 window management, and honest degradation.

Implements README-Lumen-V15.md §4, §14.1, §14.2, §19.2, A01–A04, A70:
- Multi-display bottom-row continuous topology adapted to Linux top-down (+Y) monitor coordinates.
- 1..N per-display borderless transparent Orbit windows sharing one logical rail coordinate space
  (`rail_range_lower .. rail_range_upper`), with Optical Dots mounted only on the leftmost display
  and ZERO mirroring across screens.
- Wayland `gtk4-layer-shell` (GI or ctypes) per-monitor `OVERLAY` surfaces when compositor supports
  `zwlr_layer_shell_v1`.
- X11 EWMH (`_NET_WM_STATE_ABOVE`, `SKIP_TASKBAR`, `SKIP_PAGER`, `STICKY`, `UTILITY`) + exact
  `XMoveResizeWindow` per-monitor placement, `XQueryPointer`, and `_NET_ACTIVE_WINDOW` focus restore.
- Honest Wayland `xdg-shell` degradation (e.g., GNOME Mutter without layer-shell): clamps cleanly
  to a single viewport window without mirroring, records a structured `V15PlatformCapabilityReport`,
  and emits an explicit diagnostic log entry.
"""

from __future__ import annotations

import ctypes
import logging
import os
from dataclasses import asdict, dataclass
from typing import Any, Optional

from ..capabilities import (
    CAPABILITIES,
    Gdk,
    GdkWayland,
    GdkX11,
    Gtk,
    Gtk4LayerShell,
    get_layer_shell_cdll,
    get_x11_cdll,
)
from ..platform_window import RailGeometry, X11Helper
from .tokens import V15Tokens

_LOG = logging.getLogger("lumen_linux.v15.orbit")

# GTK4 Layer Shell C enum values (gtk4-layer-shell.h)
_LS_LAYER_OVERLAY = 3
_LS_EDGE_LEFT = 0
_LS_EDGE_RIGHT = 1
_LS_EDGE_TOP = 2
_LS_EDGE_BOTTOM = 3
_LS_KEYBOARD_ON_DEMAND = 2


@dataclass(frozen=True)
class V15PlatformCapabilityReport:
    """Explicit, honest runtime capability record for Linux V15 Orbit (§4, §19.2)."""

    display_server: str  # "wayland" | "x11" | "unknown"
    backend: str  # "wayland-layer-shell-gi" | "wayland-layer-shell-ctypes" | "x11-ewmh" | "wayland-xdg-single-screen-degraded" | "gtk4-single-screen-fallback"
    positioned_overlay: bool
    multi_display_continuous: bool
    focus_restore: bool
    auto_paste: bool
    native_blur: bool
    monitor_count: int
    participating_count: int
    degradation_reason: str = ""

    @property
    def is_degraded(self) -> bool:
        return bool(self.degradation_reason)

    def to_dict(self) -> dict[str, Any]:
        data = asdict(self)
        data["is_degraded"] = self.is_degraded
        return data

    def summary_line(self) -> str:
        if self.is_degraded:
            return (
                f"Orbit[{self.backend}]: single-screen degraded "
                f"({self.participating_count}/{self.monitor_count} display) — {self.degradation_reason}"
            )
        return (
            f"Orbit[{self.backend}]: positioned={self.positioned_overlay}, "
            f"multi_display={self.multi_display_continuous} "
            f"({self.participating_count}/{self.monitor_count} displays)"
        )


@dataclass(frozen=True)
class V15MonitorGeometry:
    """Normalized Linux monitor geometry in global top-down (+Y) logical pixels."""

    id: str
    x: int
    y: int
    width: int
    height: int
    work_x: int
    work_y: int
    work_width: int
    work_height: int
    scale_factor: int = 1
    is_primary: bool = False
    connector: str = ""
    gdk_monitor: Optional[Any] = None

    @property
    def right(self) -> int:
        return self.x + self.width

    @property
    def bottom(self) -> int:
        return self.y + self.height

    @property
    def mid_y(self) -> float:
        return self.y + self.height * 0.5

    @property
    def work_bottom(self) -> int:
        return self.work_y + self.work_height

    def contains_point(self, px: float, py: float) -> bool:
        return (self.x <= px < self.right) and (self.y <= py < self.bottom)


@dataclass(frozen=True)
class V15LinuxViewportDescriptor:
    """Per-display Orbit viewport slice participating in the single logical bottom rail."""

    id: str
    viewport_index: int
    total_viewport_count: int
    screen_x: int
    screen_y: int
    screen_width: int
    screen_height: int
    panel_x: int
    panel_y: int
    panel_width: int
    panel_height: int
    # Global rail X interval covered by this display's clipped rail strip:
    # - Screen 0 (leftmost): [0, panel_width - 38] (Optical Dots occupy [0, 38))
    # - Screen k > 0: [prev_upper, prev_upper + panel_width]
    rail_range_lower: float
    rail_range_upper: float
    scale_factor: int
    shows_optical_dots: bool
    is_primary_viewport: bool
    gdk_monitor: Optional[Any] = None

    @property
    def rail_span_width(self) -> float:
        return max(1.0, self.rail_range_upper - self.rail_range_lower)

    def to_rail_geometry(self) -> RailGeometry:
        return RailGeometry(
            x=self.panel_x,
            y=self.panel_y,
            width=self.panel_width,
            height=self.panel_height,
            edge="bottom",
        )


class _X11PointerMixin:
    """Extends X11Helper with global root pointer queries via `XQueryPointer`."""

    def __init__(self) -> None:
        self._lib = get_x11_cdll()
        self._ready = False
        if self._lib is None:
            return
        try:
            self._lib.XOpenDisplay.argtypes = [ctypes.c_char_p]
            self._lib.XOpenDisplay.restype = ctypes.c_void_p
            self._lib.XCloseDisplay.argtypes = [ctypes.c_void_p]
            self._lib.XCloseDisplay.restype = ctypes.c_int
            self._lib.XDefaultRootWindow.argtypes = [ctypes.c_void_p]
            self._lib.XDefaultRootWindow.restype = ctypes.c_ulong
            self._lib.XQueryPointer.argtypes = [
                ctypes.c_void_p,
                ctypes.c_ulong,
                ctypes.POINTER(ctypes.c_ulong),
                ctypes.POINTER(ctypes.c_ulong),
                ctypes.POINTER(ctypes.c_int),
                ctypes.POINTER(ctypes.c_int),
                ctypes.POINTER(ctypes.c_int),
                ctypes.POINTER(ctypes.c_int),
                ctypes.POINTER(ctypes.c_uint),
            ]
            self._lib.XQueryPointer.restype = ctypes.c_int
            self._ready = True
        except Exception:
            self._ready = False

    def query_root_pointer(self) -> Optional[tuple[int, int]]:
        if not self._ready or self._lib is None or not os.environ.get("DISPLAY"):
            return None
        dpy = None
        try:
            dpy = self._lib.XOpenDisplay(None)
            if not dpy:
                return None
            root = self._lib.XDefaultRootWindow(dpy)
            root_ret = ctypes.c_ulong()
            child_ret = ctypes.c_ulong()
            rx = ctypes.c_int()
            ry = ctypes.c_int()
            wx = ctypes.c_int()
            wy = ctypes.c_int()
            mask = ctypes.c_uint()
            ok = self._lib.XQueryPointer(
                dpy,
                root,
                ctypes.byref(root_ret),
                ctypes.byref(child_ret),
                ctypes.byref(rx),
                ctypes.byref(ry),
                ctypes.byref(wx),
                ctypes.byref(wy),
                ctypes.byref(mask),
            )
            if ok:
                return (int(rx.value), int(ry.value))
            return None
        except Exception:
            return None
        finally:
            if dpy:
                try:
                    self._lib.XCloseDisplay(dpy)
                except Exception:
                    pass


class V15LinuxDisplayTopology:
    """Bottom-row contiguous multi-display topology solver for Linux (+Y downward)."""

    HORIZONTAL_CONTIGUITY_TOLERANCE: int = 32
    BOTTOM_EDGE_ALIGNMENT_TOLERANCE: int = 140
    VERTICAL_OCCLUSION_OVERLAP_RATIO: float = 0.25

    @classmethod
    def is_bottom_edge_exposed(
        cls,
        candidate: V15MonitorGeometry,
        all_geos: list[V15MonitorGeometry],
    ) -> bool:
        """Excludes upper-row displays occluded underneath by another display (e.g., 1×2, 2×2)."""
        for other in all_geos:
            if other.id == candidate.id:
                continue
            # Top-down +Y coordinates: `other` is below `candidate` when other.bottom > candidate.bottom.
            is_below = (other.bottom > candidate.bottom + 1) and (other.mid_y > candidate.mid_y)
            if not is_below:
                continue
            overlap = min(candidate.right, other.right) - max(candidate.x, other.x)
            if overlap >= min(candidate.width, other.width) * cls.VERTICAL_OCCLUSION_OVERLAP_RATIO:
                return False
        return True

    @classmethod
    def extract_bottom_row_candidates(cls, all_geos: list[V15MonitorGeometry]) -> list[V15MonitorGeometry]:
        if len(all_geos) <= 1:
            return list(all_geos)
        exposed = [g for g in all_geos if cls.is_bottom_edge_exposed(g, all_geos)]
        pool = exposed if exposed else list(all_geos)
        max_bottom = max(g.bottom for g in pool)
        bottom_tier = [g for g in pool if abs(g.bottom - max_bottom) <= cls.BOTTOM_EDGE_ALIGNMENT_TOLERANCE]
        selected = bottom_tier if bottom_tier else pool
        return sorted(selected, key=lambda g: (g.x, -g.bottom))

    @classmethod
    def are_horizontally_contiguous(cls, left: V15MonitorGeometry, right: V15MonitorGeometry) -> bool:
        horizontal_gap = right.x - left.right
        if abs(horizontal_gap) > cls.HORIZONTAL_CONTIGUITY_TOLERANCE:
            return False
        if abs(right.bottom - left.bottom) > cls.BOTTOM_EDGE_ALIGNMENT_TOLERANCE:
            return False
        common_h = min(
            V15Tokens.Shell.height(left.height),
            V15Tokens.Shell.height(right.height),
        )
        left_top = left.work_bottom - common_h
        right_top = right.work_bottom - common_h
        overlap_min = max(left_top, right_top)
        overlap_max = min(float(left.work_bottom), float(right.work_bottom))
        return (overlap_max - overlap_min) >= common_h * 0.45

    @classmethod
    def partition_contiguous_groups(cls, sorted_geos: list[V15MonitorGeometry]) -> list[list[V15MonitorGeometry]]:
        groups: list[list[V15MonitorGeometry]] = []
        for geo in sorted_geos:
            if groups and cls.are_horizontally_contiguous(groups[-1][-1], geo):
                groups[-1].append(geo)
            else:
                groups.append([geo])
        return groups

    @classmethod
    def select_winning_group(
        cls,
        groups: list[list[V15MonitorGeometry]],
        preferred_id: Optional[str] = None,
    ) -> list[V15MonitorGeometry]:
        if not groups:
            return []
        if preferred_id:
            for grp in groups:
                if any(g.id == preferred_id for g in grp):
                    return grp

        def _group_score(grp: list[V15MonitorGeometry]) -> tuple[int, int, int]:
            span = sum(g.width for g in grp)
            has_primary = 1 if any(g.is_primary for g in grp) else 0
            leftmost = -grp[0].x
            return (span, has_primary, leftmost)

        return max(groups, key=_group_score)

    @classmethod
    def compute_viewports_from_geometries(
        cls,
        all_geos: list[V15MonitorGeometry],
        *,
        preferred_id: Optional[str] = None,
        allow_multi_display: bool = True,
    ) -> list[V15LinuxViewportDescriptor]:
        """Pure, deterministic viewport descriptor computation (shared by live runtime and diagnostics)."""
        if not all_geos:
            fallback_h = int(round(V15Tokens.Shell.height(900.0)))
            rail_span = max(1.0, 1440.0 - V15Tokens.Rail.LEFT_SHIFT_FOR_DOTS)
            return [
                V15LinuxViewportDescriptor(
                    id="v15-fallback-0",
                    viewport_index=0,
                    total_viewport_count=1,
                    screen_x=0,
                    screen_y=0,
                    screen_width=1440,
                    screen_height=900,
                    panel_x=0,
                    panel_y=900 - fallback_h,
                    panel_width=1440,
                    panel_height=fallback_h,
                    rail_range_lower=0.0,
                    rail_range_upper=rail_span,
                    scale_factor=1,
                    shows_optical_dots=True,
                    is_primary_viewport=True,
                    gdk_monitor=None,
                )
            ]

        if len(all_geos) > 1:
            candidates = cls.extract_bottom_row_candidates(all_geos)
            groups = cls.partition_contiguous_groups(candidates)
            participating = cls.select_winning_group(groups, preferred_id=preferred_id)
        else:
            participating = list(all_geos)

        if not allow_multi_display and len(participating) > 1:
            # Honest Wayland xdg-shell degradation (§4, §19.2):
            # Never mirror or spawn unpositioned multi-screen duplicates — select 1 display only.
            chosen = (
                next((g for g in participating if preferred_id and g.id == preferred_id), None)
                or next((g for g in participating if g.is_primary), None)
                or participating[0]
            )
            participating = [chosen]

        common_height = int(
            round(min(V15Tokens.Shell.height(float(g.height)) for g in participating))
        )
        # Align bottom edge cleanly across heterogeneous displays without sliding under a bottom panel/dock
        shared_bottom = min(g.work_bottom for g in participating)

        primary_id = (
            next((g.id for g in participating if preferred_id and g.id == preferred_id), None)
            or next((g.id for g in participating if g.is_primary), None)
            or participating[0].id
        )

        result: list[V15LinuxViewportDescriptor] = []
        cursor = 0.0
        total = len(participating)

        for idx, geo in enumerate(participating):
            shows_dots = idx == 0
            min_safe_y = geo.work_y
            max_safe_y = max(geo.work_y, geo.work_bottom - common_height)
            desired_y = shared_bottom - common_height
            panel_y = max(min_safe_y, min(max_safe_y, desired_y))
            panel_w = max(320, geo.width)
            strip_w = max(1.0, float(panel_w) - (V15Tokens.Rail.LEFT_SHIFT_FOR_DOTS if shows_dots else 0.0))

            result.append(
                V15LinuxViewportDescriptor(
                    id=geo.id,
                    viewport_index=idx,
                    total_viewport_count=total,
                    screen_x=geo.x,
                    screen_y=geo.y,
                    screen_width=geo.width,
                    screen_height=geo.height,
                    panel_x=geo.x,
                    panel_y=panel_y,
                    panel_width=panel_w,
                    panel_height=common_height,
                    rail_range_lower=cursor,
                    rail_range_upper=cursor + strip_w,
                    scale_factor=max(1, geo.scale_factor),
                    shows_optical_dots=shows_dots,
                    is_primary_viewport=(geo.id == primary_id),
                    gdk_monitor=geo.gdk_monitor,
                )
            )
            cursor += strip_w

        return result


class V15LinuxPlatformOrbitHelper:
    """Platform bridge for multi-viewport Orbit window placement, focus restore, and capability reporting."""

    def __init__(self) -> None:
        self._x11 = X11Helper()
        self._x11_pointer = _X11PointerMixin()
        self._layer_shell_windows: set[int] = set()
        self._own_xids: set[int] = set()
        self._saved_focus_xid: Optional[int] = None
        self._last_logged_degradation: Optional[str] = None
        self._last_report: Optional[V15PlatformCapabilityReport] = None

    @property
    def last_report(self) -> Optional[V15PlatformCapabilityReport]:
        return self._last_report

    @staticmethod
    def detect_display_server() -> str:
        display = Gdk.Display.get_default()
        if display is not None:
            if GdkWayland is not None:
                try:
                    if isinstance(display, GdkWayland.WaylandDisplay):
                        return "wayland"
                except Exception:
                    pass
            if GdkX11 is not None:
                try:
                    if isinstance(display, GdkX11.X11Display):
                        return "x11"
                except Exception:
                    pass
            cls_name = type(display).__name__.lower()
            if "wayland" in cls_name:
                return "wayland"
            if "x11" in cls_name:
                return "x11"
        if os.environ.get("WAYLAND_DISPLAY"):
            return "wayland"
        if os.environ.get("DISPLAY"):
            return "x11"
        return "unknown"

    @classmethod
    def probe_layer_shell_backend(cls) -> Optional[str]:
        """Returns `'wayland-layer-shell-gi'` or `'wayland-layer-shell-ctypes'` if active compositor supports it."""
        if cls.detect_display_server() != "wayland":
            return None
        if Gtk4LayerShell is not None:
            try:
                if Gtk4LayerShell.is_supported():
                    return "wayland-layer-shell-gi"
            except Exception:
                pass
        cdll = get_layer_shell_cdll()
        if cdll is not None:
            try:
                cdll.gtk_layer_is_supported.restype = ctypes.c_int
                if cdll.gtk_layer_is_supported():
                    return "wayland-layer-shell-ctypes"
            except Exception:
                pass
        return None

    @classmethod
    def probe_capability_summary(cls) -> V15PlatformCapabilityReport:
        """Non-mutating probe usable by `--capabilities` even before creating Orbit windows."""
        helper = cls()
        _, report = helper.compute_topology_and_report(log_degradation=False)
        return report

    def enumerate_monitors(self) -> list[V15MonitorGeometry]:
        display = Gdk.Display.get_default()
        if display is None:
            return []

        workarea = self._x11.get_workarea() if self.detect_display_server() == "x11" else None
        monitors = display.get_monitors()
        count = monitors.get_n_items() if monitors is not None else 0
        geos: list[V15MonitorGeometry] = []

        for idx in range(count):
            mon = monitors.get_item(idx)
            if mon is None:
                continue
            g = mon.get_geometry()
            mx, my, mw, mh = int(g.x), int(g.y), max(1, int(g.width)), max(1, int(g.height))
            connector = ""
            try:
                connector = str(mon.get_connector() or "")
            except Exception:
                connector = ""
            scale = 1
            try:
                scale = max(1, int(mon.get_scale_factor()))
            except Exception:
                scale = 1

            # Intersect global X11 _NET_WORKAREA with this monitor only when it overlaps cleanly.
            wx, wy, ww, wh = mx, my, mw, mh
            if workarea is not None:
                ax, ay, aw, ah = workarea
                ix1 = max(mx, ax)
                iy1 = max(my, ay)
                ix2 = min(mx + mw, ax + aw)
                iy2 = min(my + mh, ay + ah)
                if (ix2 - ix1) >= int(mw * 0.6) and (iy2 - iy1) >= int(mh * 0.6):
                    wx, wy, ww, wh = ix1, iy1, ix2 - ix1, iy2 - iy1

            mon_id = f"v15-mon-{connector}" if connector else f"v15-mon-{idx}-{mx}x{my}-{mw}x{mh}"
            geos.append(
                V15MonitorGeometry(
                    id=mon_id,
                    x=mx,
                    y=my,
                    width=mw,
                    height=mh,
                    work_x=wx,
                    work_y=wy,
                    work_width=ww,
                    work_height=wh,
                    scale_factor=scale,
                    is_primary=(idx == 0),
                    connector=connector,
                    gdk_monitor=mon,
                )
            )
        return geos

    def query_pointer_xy(self) -> Optional[tuple[int, int]]:
        if self.detect_display_server() == "x11":
            return self._x11_pointer.query_root_pointer()
        return None

    def compute_topology_and_report(
        self,
        *,
        log_degradation: bool = True,
    ) -> tuple[list[V15LinuxViewportDescriptor], V15PlatformCapabilityReport]:
        """Computes active bottom-row viewports and an honest capability/degradation report."""
        server = self.detect_display_server()
        all_geos = self.enumerate_monitors()
        monitor_count = len(all_geos)

        pointer_xy = self.query_pointer_xy()
        preferred_id: Optional[str] = None
        if pointer_xy is not None:
            px, py = pointer_xy
            hit = next((g for g in all_geos if g.contains_point(px, py)), None)
            if hit is not None:
                preferred_id = hit.id

        backend: str
        positioned_overlay = False
        allow_multi = False
        focus_restore = False
        degradation_reason = ""

        if server == "wayland":
            ls_backend = self.probe_layer_shell_backend()
            if ls_backend is not None:
                backend = ls_backend
                positioned_overlay = True
                allow_multi = True
                focus_restore = False
            else:
                backend = "wayland-xdg-single-screen-degraded"
                positioned_overlay = False
                allow_multi = False
                focus_restore = False
                extra = (
                    f" ({monitor_count} displays detected; bound to single primary display without mirroring)"
                    if monitor_count > 1
                    else ""
                )
                degradation_reason = (
                    "Wayland compositor does not support zwlr_layer_shell_v1 or gtk4-layer-shell is not installed; "
                    "standard xdg-shell disallows client global window placement and cross-monitor spanning, so "
                    f"Orbit honestly degrades to a single-display bottom viewport{extra}."
                )
        elif server == "x11" and CAPABILITIES.has_libx11:
            backend = "x11-ewmh"
            positioned_overlay = True
            allow_multi = True
            focus_restore = True
        else:
            backend = "gtk4-single-screen-fallback"
            positioned_overlay = False
            allow_multi = False
            focus_restore = False
            degradation_reason = (
                f"Display backend '{server}' lacks both gtk4-layer-shell and libX11 positioning; "
                "Orbit degrades honestly to a single undecorated viewport window."
            )

        descriptors = V15LinuxDisplayTopology.compute_viewports_from_geometries(
            all_geos,
            preferred_id=preferred_id,
            allow_multi_display=allow_multi,
        )

        report = V15PlatformCapabilityReport(
            display_server=server,
            backend=backend,
            positioned_overlay=positioned_overlay,
            multi_display_continuous=(allow_multi and (len(descriptors) > 1 or monitor_count <= 1)),
            focus_restore=focus_restore,
            auto_paste=False,
            native_blur=False,
            monitor_count=monitor_count,
            participating_count=len(descriptors),
            degradation_reason=degradation_reason,
        )
        self._last_report = report

        if log_degradation and report.is_degraded and report.degradation_reason != self._last_logged_degradation:
            self._last_logged_degradation = report.degradation_reason
            _LOG.warning("%s", report.summary_line())

        return descriptors, report

    # ------------------------------------------------------------------
    # Per-Viewport Window Configuration (Wayland Layer-Shell / X11 EWMH)
    # ------------------------------------------------------------------

    def prepare_before_realize(
        self,
        window: Gtk.Window,
        descriptor: V15LinuxViewportDescriptor,
    ) -> bool:
        """Configures borderless transparent overlay flags and (if Wayland layer-shell) monitor anchor."""
        window.set_decorated(False)
        window.set_resizable(False)
        window.set_hide_on_close(True)

        if self.detect_display_server() != "wayland":
            return False

        win_key = id(window)
        ls_backend = self.probe_layer_shell_backend()
        if ls_backend == "wayland-layer-shell-gi" and Gtk4LayerShell is not None:
            try:
                if win_key not in self._layer_shell_windows:
                    Gtk4LayerShell.init_for_window(window)
                    Gtk4LayerShell.set_namespace(window, f"lumen-v15-orbit-{descriptor.viewport_index}")
                    Gtk4LayerShell.set_layer(window, Gtk4LayerShell.Layer.OVERLAY)
                    Gtk4LayerShell.set_exclusive_zone(window, 0)
                    Gtk4LayerShell.set_keyboard_mode(window, Gtk4LayerShell.KeyboardMode.ON_DEMAND)
                    self._layer_shell_windows.add(win_key)
                if descriptor.gdk_monitor is not None and hasattr(Gtk4LayerShell, "set_monitor"):
                    Gtk4LayerShell.set_monitor(window, descriptor.gdk_monitor)
                Gtk4LayerShell.set_anchor(window, Gtk4LayerShell.Edge.LEFT, True)
                Gtk4LayerShell.set_anchor(window, Gtk4LayerShell.Edge.RIGHT, True)
                Gtk4LayerShell.set_anchor(window, Gtk4LayerShell.Edge.TOP, False)
                Gtk4LayerShell.set_anchor(window, Gtk4LayerShell.Edge.BOTTOM, True)
                return True
            except Exception as exc:
                _LOG.warning("gtk4-layer-shell GI setup failed; falling back gracefully: %s", exc)
                return False

        if ls_backend == "wayland-layer-shell-ctypes":
            cdll = get_layer_shell_cdll()
            raw_win = getattr(window, "__gpointer__", None)
            if cdll is not None and raw_win is not None:
                try:
                    win_ptr = ctypes.c_void_p(int(raw_win))
                    if win_key not in self._layer_shell_windows:
                        cdll.gtk_layer_init_for_window(win_ptr)
                        cdll.gtk_layer_set_namespace(
                            win_ptr, f"lumen-v15-orbit-{descriptor.viewport_index}".encode("utf-8")
                        )
                        cdll.gtk_layer_set_layer(win_ptr, _LS_LAYER_OVERLAY)
                        cdll.gtk_layer_set_exclusive_zone(win_ptr, 0)
                        cdll.gtk_layer_set_keyboard_mode(win_ptr, _LS_KEYBOARD_ON_DEMAND)
                        self._layer_shell_windows.add(win_key)
                    raw_mon = getattr(descriptor.gdk_monitor, "__gpointer__", None)
                    if raw_mon is not None and hasattr(cdll, "gtk_layer_set_monitor"):
                        cdll.gtk_layer_set_monitor(win_ptr, ctypes.c_void_p(int(raw_mon)))
                    cdll.gtk_layer_set_anchor(win_ptr, _LS_EDGE_LEFT, 1)
                    cdll.gtk_layer_set_anchor(win_ptr, _LS_EDGE_RIGHT, 1)
                    cdll.gtk_layer_set_anchor(win_ptr, _LS_EDGE_TOP, 0)
                    cdll.gtk_layer_set_anchor(win_ptr, _LS_EDGE_BOTTOM, 1)
                    return True
                except Exception as exc:
                    _LOG.warning("gtk4-layer-shell ctypes setup failed; falling back gracefully: %s", exc)
                    return False

        return False

    def apply_window_geometry(
        self,
        window: Gtk.Window,
        descriptor: V15LinuxViewportDescriptor,
        *,
        y_offset: int = 0,
    ) -> None:
        """Applies exact size and (on X11) EWMH keep-above + skip-taskbar + exact monitor placement."""
        if id(window) in self._layer_shell_windows:
            window.set_default_size(-1, descriptor.panel_height)
            window.set_size_request(-1, descriptor.panel_height)
            if Gtk4LayerShell is not None and descriptor.gdk_monitor is not None:
                try:
                    Gtk4LayerShell.set_monitor(window, descriptor.gdk_monitor)
                except Exception:
                    pass
            return

        window.set_default_size(descriptor.panel_width, descriptor.panel_height)
        window.set_size_request(descriptor.panel_width, descriptor.panel_height)

        if self.detect_display_server() == "x11":
            xid = self.window_xid(window)
            if xid:
                self._own_xids.add(xid)
                geom = RailGeometry(
                    x=descriptor.panel_x,
                    y=descriptor.panel_y + int(y_offset),
                    width=descriptor.panel_width,
                    height=descriptor.panel_height,
                    edge="bottom",
                )
                self._x11.configure_floating_rail(xid, geom)

    def forget_window(self, window: Gtk.Window) -> None:
        self._layer_shell_windows.discard(id(window))
        xid = self.window_xid(window)
        if xid:
            self._own_xids.discard(xid)

    # ------------------------------------------------------------------
    # Foreground OS Focus Capture & Restore (X11)
    # ------------------------------------------------------------------

    @staticmethod
    def window_xid(window: Gtk.Window) -> Optional[int]:
        surface = window.get_surface()
        if surface is None:
            return None
        if GdkX11 is not None and isinstance(surface, GdkX11.X11Surface):
            try:
                return int(surface.get_xid())
            except Exception:
                return None
        if hasattr(surface, "get_xid"):
            try:
                return int(surface.get_xid())
            except Exception:
                return None
        return None

    def register_own_window(self, window: Gtk.Window) -> None:
        xid = self.window_xid(window)
        if xid:
            self._own_xids.add(xid)

    def capture_foreground_focus(self, own_windows: list[Gtk.Window]) -> None:
        for w in own_windows:
            self.register_own_window(w)
        if self.detect_display_server() == "x11":
            active = self._x11.get_active_window()
            if active and active not in self._own_xids:
                self._saved_focus_xid = active

    def restore_foreground_focus(self) -> bool:
        xid = self._saved_focus_xid
        self._saved_focus_xid = None
        if xid and self.detect_display_server() == "x11":
            return self._x11.restore_active_window(xid)
        return False
