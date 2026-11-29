"""V15 Native Library App Management Window (3-pane GNOME/GTK4 strict rewrite).

Implements `docs/architecture/lumen-v15-exact-tokens.md`, `body[data-platform=gnome]` from
`docs/design/v15/paste-lumen-v15.html`, and `README-Lumen-V15.md`:
- Real native system `Gtk.HeaderBar` (`48px`, `show_title_buttons=True`, zero self-drawn fake buttons).
- 3-pane `_V15ThreePaneLayout`:
  - Sidebar `192px` (`380ms cubic-bezier(.28, .58, .26, 1)` interruptible collapse)
  - Workspace column (`AppTop` + `History` list/gallery OR `Settings`)
  - Draggable `5px` splitter + cardless Inspector `clamp(330px, 48%, 620px)` (`380ms` collapse)
- Strictly ZERO global bottom footer bar and ZERO "本地资料库" status block.
- Full behaviors: search (content + source), sorting, pinning, delete + undo (`/items/{id}/restore`,
  404-only fallback), batch multi-select, new text dialog, inline text editing, advanced settings,
  Orbit launcher, and `Space` / preview-button Quick Look (`V15QuickLookWindow`).
"""

from __future__ import annotations

import time
from typing import Callable, Optional

from gi.repository import Graphene, Gsk, Pango

from ..api import ClipboardStore
from ..capabilities import Adw, Gdk, Gio, GLib, Gtk
from ..models import ClipboardItem
from .identity import FILTERABLE_LOGICAL_CATEGORIES, LogicalCategory, V15ContentIdentityRegistry, V15SourceAttribution
from .quicklook_window import V15QuickLookSource, V15QuickLookWindow
from .library_history import V15LibraryAppTopView, V15LibraryHistoryView
from .library_inspector import V15LibraryInspectorView
from .library_settings import V15LibrarySettingsView
from .library_sidebar import V15LibrarySidebarView
from .library_tokens import (
    V15LibCssProvider,
    V15LibTokens,
    V15LibraryNavSection,
    V15LibraryPrefs,
    V15LibrarySortMode,
    V15LibraryViewMode,
)
from .materials import V15ToastBannerWidget
from .tokens import V15Color, V15Motion


_BaseAppWindow = Adw.ApplicationWindow if Adw is not None else Gtk.ApplicationWindow


def _gdk_rect(x: int, y: int, width: int, height: int) -> Gdk.Rectangle:
    r = Gdk.Rectangle()
    r.x = int(x)
    r.y = int(y)
    r.width = max(0, int(width))
    r.height = max(0, int(height))
    return r


# ---------------------------------------------------------------------------
# 5px Draggable Inspector Splitter (.splitter)
# ---------------------------------------------------------------------------


class _V15LibrarySplitterWidget(Gtk.Widget):
    """Exact 5px interactive divider between History and cardless Inspector."""

    def __init__(
        self,
        *,
        on_drag_begin: Optional[Callable[[], None]] = None,
        on_drag_delta: Optional[Callable[[float], None]] = None,
        on_drag_end: Optional[Callable[[], None]] = None,
        on_step: Optional[Callable[[float], None]] = None,
        on_reset: Optional[Callable[[], None]] = None,
    ) -> None:
        super().__init__()
        self.set_hexpand(False)
        self.set_vexpand(True)
        self.set_focusable(True)
        self.set_accessible_role(Gtk.AccessibleRole.SEPARATOR)
        self.update_property([Gtk.AccessibleProperty.LABEL], ["调整详情面板宽度"])
        self.set_cursor(Gdk.Cursor.new_from_name("col-resize", None))

        self.on_drag_begin = on_drag_begin
        self.on_drag_delta = on_drag_delta
        self.on_drag_end = on_drag_end
        self.on_step = on_step
        self.on_reset = on_reset

        self._is_dark = V15Motion.is_dark_theme()
        self._hovered = False
        self._dragging = False
        self._opacity = 1.0

        motion = Gtk.EventControllerMotion.new()
        motion.connect("enter", lambda *_: self._set_hovered(True))
        motion.connect("leave", lambda *_: self._set_hovered(False))
        self.add_controller(motion)

        drag = Gtk.GestureDrag.new()
        drag.set_button(1)
        drag.connect("drag-begin", self._on_drag_begin)
        drag.connect("drag-update", self._on_drag_update)
        drag.connect("drag-end", self._on_drag_end)
        self.add_controller(drag)

        dbl = Gtk.GestureClick.new()
        dbl.set_button(1)
        dbl.connect("pressed", self._on_click_pressed)
        self.add_controller(dbl)

        key = Gtk.EventControllerKey.new()
        key.connect("key-pressed", self._on_key_pressed)
        self.add_controller(key)
        self.connect("notify::has-focus", lambda *_: self.queue_draw())

    def do_measure(self, orientation: Gtk.Orientation, for_size: int) -> tuple[int, int, int, int]:
        if orientation == Gtk.Orientation.HORIZONTAL:
            return (0, int(V15LibTokens.Layout.SPLITTER_WIDTH), -1, -1)
        return (0, 0, -1, -1)

    def apply_theme(self, is_dark: bool) -> None:
        self._is_dark = bool(is_dark)
        self.queue_draw()

    def set_progress(self, progress: float) -> None:
        p = max(0.0, min(1.0, float(progress)))
        self._opacity = p
        active = p > 0.05
        self.set_can_target(active)
        self.set_sensitive(active)
        self.queue_draw()

    def _set_hovered(self, flag: bool) -> None:
        self._hovered = flag
        self.queue_draw()

    def _on_click_pressed(self, _g: Gtk.GestureClick, n_press: int, _x: float, _y: float) -> None:
        if n_press == 2 and self.on_reset is not None:
            self.on_reset()

    def _on_drag_begin(self, _g: Gtk.GestureDrag, _sx: float, _sy: float) -> None:
        self._dragging = True
        self.queue_draw()
        if self.on_drag_begin is not None:
            self.on_drag_begin()

    def _on_drag_update(self, _g: Gtk.GestureDrag, ox: float, _oy: float) -> None:
        if self.on_drag_delta is not None:
            self.on_drag_delta(float(ox))

    def _on_drag_end(self, _g: Gtk.GestureDrag, _ox: float, _oy: float) -> None:
        self._dragging = False
        self.queue_draw()
        if self.on_drag_end is not None:
            self.on_drag_end()

    def _on_key_pressed(self, _c: Gtk.EventControllerKey, keyval: int, _kc: int, _st: Gdk.ModifierType) -> bool:
        if keyval == Gdk.KEY_Left and self.on_step is not None:
            self.on_step(20.0)
            return True
        if keyval == Gdk.KEY_Right and self.on_step is not None:
            self.on_step(-20.0)
            return True
        return False

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 1.0 or h < 1.0 or self._opacity <= 0.01:
            return
        p = V15LibTokens.palette(self._is_dark)
        line_x = round((w - 1.0) * 0.5)
        if self._dragging or self._hovered or self.has_visible_focus():
            col = p.accent.scaled_alpha(0.75 * self._opacity)
            line_w = 2.0 if self._dragging else 1.5
            snapshot.append_color(col.to_gdk(), Graphene.Rect().init(max(0.0, (w - line_w) * 0.5), 0.0, line_w, h))
        else:
            col = p.line.scaled_alpha(self._opacity)
            snapshot.append_color(col.to_gdk(), Graphene.Rect().init(line_x, 0.0, 1.0, h))


# ---------------------------------------------------------------------------
# Continuous 380ms 3-Pane Layout Container
# ---------------------------------------------------------------------------


class _V15ThreePaneLayout(Gtk.Widget):
    """Owns [sidebar, workspace_col, splitter, inspector] with continuous 380ms collapse animations."""

    def __init__(
        self,
        sidebar: V15LibrarySidebarView,
        workspace_col: Gtk.Widget,
        splitter: _V15LibrarySplitterWidget,
        inspector: V15LibraryInspectorView,
        *,
        on_width_changed: Optional[Callable[[int, int], None]] = None,
    ) -> None:
        super().__init__()
        self.set_hexpand(True)
        self.set_vexpand(True)
        self.set_overflow(Gtk.Overflow.HIDDEN)

        self._sidebar: Optional[V15LibrarySidebarView] = sidebar
        self._workspace: Optional[Gtk.Widget] = workspace_col
        self._splitter: Optional[_V15LibrarySplitterWidget] = splitter
        self._inspector: Optional[V15LibraryInspectorView] = inspector
        self.on_width_changed = on_width_changed

        for child in (sidebar, workspace_col, splitter, inspector):
            child.set_parent(self)

        self._sidebar_open = True
        self._inspector_open = True
        self._sidebar_p = 1.0
        self._inspector_p = 1.0

        self._preferred_inspector_w: Optional[float] = V15LibraryPrefs.saved_inspector_width()
        self._drag_origin_inspector_w: float = float(V15LibTokens.Layout.INSPECTOR_MIN_WIDTH)
        self._last_reported_dims: tuple[int, int] = (0, 0)
        self._width_idle_id = 0

        # Interruptible 380ms collapse animators (driven by one shared tick callback)
        self._tick_id = 0
        self._s_from = 1.0
        self._s_to = 1.0
        self._s_start_us = 0
        self._s_dur_us = 0

        self._i_from = 1.0
        self._i_to = 1.0
        self._i_start_us = 0
        self._i_dur_us = 0

    def do_dispose(self) -> None:
        if self._tick_id:
            try:
                self.remove_tick_callback(self._tick_id)
            except Exception:
                pass
            self._tick_id = 0
        if self._width_idle_id:
            try:
                GLib.source_remove(self._width_idle_id)
            except Exception:
                pass
            self._width_idle_id = 0
        for attr in ("_sidebar", "_workspace", "_splitter", "_inspector"):
            w = getattr(self, attr, None)
            if w is not None:
                w.unparent()
                setattr(self, attr, None)
        Gtk.Widget.do_dispose(self)

    @property
    def sidebar_open(self) -> bool:
        return self._sidebar_open

    @property
    def inspector_open(self) -> bool:
        return self._inspector_open

    def set_sidebar_open(self, is_open: bool, animated: bool = True) -> None:
        nxt = bool(is_open)
        self._sidebar_open = nxt
        target = 1.0 if nxt else 0.0
        if not animated or not V15Motion.is_enabled() or not self.get_mapped():
            self._sidebar_p = self._s_from = self._s_to = target
            self._s_dur_us = 0
            self._sync_child_progress()
            self.queue_allocate()
            return
        self._s_from = self._sidebar_p
        self._s_to = target
        self._s_start_us = GLib.get_monotonic_time()
        self._s_dur_us = int(round(V15LibTokens.Layout.PANE_COLLAPSE_DURATION * 1_000_000))
        self._ensure_tick()

    def set_inspector_open(self, is_open: bool, animated: bool = True) -> None:
        nxt = bool(is_open)
        self._inspector_open = nxt
        target = 1.0 if nxt else 0.0
        if not animated or not V15Motion.is_enabled() or not self.get_mapped():
            self._inspector_p = self._i_from = self._i_to = target
            self._i_dur_us = 0
            self._sync_child_progress()
            self.queue_allocate()
            return
        self._i_from = self._inspector_p
        self._i_to = target
        self._i_start_us = GLib.get_monotonic_time()
        self._i_dur_us = int(round(V15LibTokens.Layout.PANE_COLLAPSE_DURATION * 1_000_000))
        self._ensure_tick()

    def begin_splitter_drag(self) -> None:
        body_w = self._current_body_width()
        self._drag_origin_inspector_w = V15LibTokens.Layout.clamped_inspector_width(
            self._preferred_inspector_w,
            body_w,
        )

    def update_splitter_drag(self, delta_x: float) -> None:
        # Dragging splitter left (negative delta_x) widens Inspector synchronously 1:1
        body_w = self._current_body_width()
        proposed = self._drag_origin_inspector_w - float(delta_x)
        self._preferred_inspector_w = V15LibTokens.Layout.clamped_inspector_width(proposed, body_w)
        self.queue_allocate()

    def end_splitter_drag(self) -> None:
        if self._preferred_inspector_w is not None:
            V15LibraryPrefs.set_saved_inspector_width(self._preferred_inspector_w)

    def step_inspector_width(self, delta_w: float) -> None:
        body_w = self._current_body_width()
        cur = V15LibTokens.Layout.clamped_inspector_width(self._preferred_inspector_w, body_w)
        self._preferred_inspector_w = V15LibTokens.Layout.clamped_inspector_width(cur + delta_w, body_w)
        V15LibraryPrefs.set_saved_inspector_width(self._preferred_inspector_w)
        self.queue_allocate()

    def reset_inspector_width(self) -> None:
        self._preferred_inspector_w = None
        V15LibraryPrefs.set_saved_inspector_width(None)
        self.queue_allocate()

    def _current_body_width(self) -> float:
        total_w = max(float(V15LibTokens.Layout.MIN_WINDOW_WIDTH), float(self.get_width()))
        side_w = V15LibTokens.Layout.SIDEBAR_WIDTH * self._sidebar_p
        return max(360.0, total_w - side_w)

    def _ensure_tick(self) -> None:
        if not self._tick_id:
            self._tick_id = self.add_tick_callback(self._on_tick)

    def _on_tick(self, _w: Gtk.Widget, _clock: object) -> bool:
        now = GLib.get_monotonic_time()
        curve = V15LibTokens.Layout.PANE_COLLAPSE_CURVE
        active = False

        if self._s_dur_us > 0:
            raw = max(0.0, min(1.0, (now - self._s_start_us) / float(self._s_dur_us)))
            self._sidebar_p = self._s_from + (self._s_to - self._s_from) * curve.evaluate(raw)
            if raw >= 1.0:
                self._sidebar_p = self._s_to
                self._s_dur_us = 0
            else:
                active = True

        if self._i_dur_us > 0:
            raw = max(0.0, min(1.0, (now - self._i_start_us) / float(self._i_dur_us)))
            self._inspector_p = self._i_from + (self._i_to - self._i_from) * curve.evaluate(raw)
            if raw >= 1.0:
                self._inspector_p = self._i_to
                self._i_dur_us = 0
            else:
                active = True

        self._sync_child_progress()
        self.queue_allocate()

        if not active:
            self._tick_id = 0
            return False
        return True

    def _sync_child_progress(self) -> None:
        if self._sidebar is not None:
            self._sidebar.set_collapse_progress(self._sidebar_p)
        if self._splitter is not None:
            self._splitter.set_progress(self._inspector_p)
        if self._inspector is not None:
            self._inspector.set_collapse_progress(self._inspector_p)

    def do_measure(self, orientation: Gtk.Orientation, for_size: int) -> tuple[int, int, int, int]:
        if orientation == Gtk.Orientation.HORIZONTAL:
            return (V15LibTokens.Layout.MIN_WINDOW_WIDTH, V15LibTokens.Layout.DEFAULT_WINDOW_WIDTH, -1, -1)
        return (V15LibTokens.Layout.MIN_WINDOW_HEIGHT - 48, V15LibTokens.Layout.DEFAULT_WINDOW_HEIGHT - 48, -1, -1)

    def _emit_width_changed(self) -> bool:
        self._width_idle_id = 0
        win_w, work_w = self._last_reported_dims
        if self.on_width_changed is not None and win_w > 0:
            self.on_width_changed(win_w, work_w)
        return False

    def do_size_allocate(self, width: int, height: int, baseline: int) -> None:
        if width <= 0 or height <= 0:
            return

        layout = V15LibTokens.Layout
        side_w = int(round(layout.SIDEBAR_WIDTH * self._sidebar_p))
        body_w = max(1.0, float(width - side_w))
        target_insp_w = layout.clamped_inspector_width(self._preferred_inspector_w, body_w)
        insp_w = int(round(target_insp_w * self._inspector_p))
        split_w = int(round(layout.SPLITTER_WIDTH * self._inspector_p)) if self._inspector_p > 0.02 else 0
        work_w = max(0, width - side_w - split_w - insp_w)

        dims = (width, work_w)
        if dims != self._last_reported_dims:
            self._last_reported_dims = dims
            if not self._width_idle_id:
                self._width_idle_id = GLib.idle_add(self._emit_width_changed, priority=GLib.PRIORITY_DEFAULT)

        if self._sidebar is not None:
            self._sidebar.measure(Gtk.Orientation.HORIZONTAL, height)
            self._sidebar.allocate(side_w, height, baseline, None)

        if self._workspace is not None:
            self._workspace.measure(Gtk.Orientation.HORIZONTAL, height)
            t_work = Gsk.Transform.new().translate(Graphene.Point().init(float(side_w), 0.0)) if side_w > 0 else None
            self._workspace.allocate(work_w, height, baseline, t_work)

        if self._splitter is not None:
            self._splitter.measure(Gtk.Orientation.HORIZONTAL, height)
            sx = float(side_w + work_w)
            t_split = Gsk.Transform.new().translate(Graphene.Point().init(sx, 0.0)) if sx > 0 else None
            self._splitter.allocate(split_w, height, baseline, t_split)

        if self._inspector is not None:
            self._inspector.set_locked_layout_width(target_insp_w, queue=False)
            self._inspector.measure(Gtk.Orientation.HORIZONTAL, height)
            ix = float(side_w + work_w + split_w)
            t_insp = Gsk.Transform.new().translate(Graphene.Point().init(ix, 0.0)) if ix > 0 else None
            self._inspector.allocate(insp_w, height, baseline, t_insp)


# ---------------------------------------------------------------------------
# New Clipboard Text Modal Dialog (Ctrl+N)
# ---------------------------------------------------------------------------


class _V15NewTextDialog(Gtk.Window):
    """Native transient modal for creating a new text/link clipboard record."""

    def __init__(
        self,
        parent: Gtk.Window,
        *,
        is_dark: bool,
        on_submit: Callable[[str], None],
    ) -> None:
        super().__init__(transient_for=parent, modal=True, title="新建剪贴板记录")
        self.add_css_class("v15-lib-window")
        if is_dark:
            self.add_css_class("v15-dark")
        self.set_default_size(480, 300)
        self.set_resizable(True)
        self._on_submit = on_submit

        root = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=12)
        root.set_margin_top(16)
        root.set_margin_bottom(16)
        root.set_margin_start(18)
        root.set_margin_end(18)

        lbl = Gtk.Label(label="输入文本、代码片段或链接，将立即保存到资料库：")
        lbl.add_css_class("v15-lib-row-sub")
        lbl.set_xalign(0.0)
        root.append(lbl)

        self._tv = Gtk.TextView()
        self._tv.add_css_class("v15-lib-editor-view")
        self._tv.set_wrap_mode(Gtk.WrapMode.WORD_CHAR)
        self._tv.set_left_margin(10)
        self._tv.set_right_margin(10)
        self._tv.set_top_margin(10)
        self._tv.set_bottom_margin(10)
        self._tv.set_vexpand(True)

        sw = Gtk.ScrolledWindow()
        sw.set_policy(Gtk.PolicyType.NEVER, Gtk.PolicyType.AUTOMATIC)
        sw.set_vexpand(True)
        sw.set_child(self._tv)
        root.append(sw)

        bar = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=8)
        hint = Gtk.Label(label="Ctrl+Enter 保存 · Esc 取消")
        hint.add_css_class("v15-lib-muted")
        hint.set_hexpand(True)
        hint.set_xalign(0.0)

        cancel_btn = Gtk.Button(label="取消")
        cancel_btn.add_css_class("v15-lib-secondary-btn")
        cancel_btn.connect("clicked", lambda _b: self.close())

        ok_btn = Gtk.Button(label="创建记录")
        ok_btn.add_css_class("v15-lib-primary-btn")
        ok_btn.connect("clicked", lambda _b: self._submit())

        bar.append(hint)
        bar.append(cancel_btn)
        bar.append(ok_btn)
        root.append(bar)

        key = Gtk.EventControllerKey.new()
        key.set_propagation_phase(Gtk.PropagationPhase.CAPTURE)
        key.connect("key-pressed", self._on_key)
        self.add_controller(key)

        self.set_child(root)

    def _on_key(self, _c: Gtk.EventControllerKey, keyval: int, _kc: int, state: Gdk.ModifierType) -> bool:
        ctrl = bool(state & Gdk.ModifierType.CONTROL_MASK)
        if keyval == Gdk.KEY_Escape:
            self.close()
            return True
        if ctrl and keyval in (Gdk.KEY_Return, Gdk.KEY_KP_Enter):
            self._submit()
            return True
        return False

    def _submit(self) -> None:
        buf = self._tv.get_buffer()
        text = buf.get_text(buf.get_start_iter(), buf.get_end_iter(), True)
        if not text.strip():
            return
        self.close()
        self._on_submit(text)


# ---------------------------------------------------------------------------
# Main V15 Library App Management Window
# ---------------------------------------------------------------------------


class V15LibraryWindow(_BaseAppWindow):
    """Strict V15 App Management Window for GNOME/Linux GTK4."""

    def __init__(self, application: Optional[Gtk.Application] = None) -> None:
        super().__init__(application=application, title="Lumen")
        V15LibCssProvider.ensure_installed()
        self.add_css_class("v15-lib-window")
        self.set_default_size(
            V15LibTokens.Layout.DEFAULT_WINDOW_WIDTH,
            V15LibTokens.Layout.DEFAULT_WINDOW_HEIGHT,
        )
        self.set_size_request(
            V15LibTokens.Layout.MIN_WINDOW_WIDTH,
            V15LibTokens.Layout.MIN_WINDOW_HEIGHT,
        )
        self.set_hide_on_close(True)

        self._store = ClipboardStore.shared()
        self._identity = V15ContentIdentityRegistry.shared()

        # Public callbacks matching app.py contract
        self.on_open_orbit: Optional[Callable[[], None]] = None
        self.on_quick_orbit_position_changed: Optional[Callable[[str], None]] = None

        # State
        self._section: V15LibraryNavSection = V15LibraryNavSection.all_items()
        self._last_non_settings_section: V15LibraryNavSection = V15LibraryNavSection.all_items()
        self._inspector_open_before_settings: bool = True
        self._search_query: str = ""
        self._view_mode: V15LibraryViewMode = V15LibraryPrefs.view_mode()
        self._sort_mode: V15LibrarySortMode = V15LibraryPrefs.sort_mode()
        self._filtered_items: list[ClipboardItem] = []
        self._selected_ids: set[str] = set()
        self._primary_id: Optional[str] = None
        self._anchor_id: Optional[str] = None
        self._context_popover: Optional[Gtk.PopoverMenu] = None
        self._context_action_group: Optional[Gio.SimpleActionGroup] = None
        self._active_modal: Optional[Gtk.Window] = None
        self._syncing_header_toggles: bool = False

        self._build_ui()
        self._install_keyboard_controller()
        self._apply_theme(V15Motion.is_dark_theme())

        self._obs_id = self._store.add_observer(self._on_store_event)
        self._rebuild_data(preserve_selection=True)

    # ------------------------------------------------------------------
    # UI Construction (Native AdwHeaderBar/GtkHeaderBar + 3-Pane + Toast)
    # ------------------------------------------------------------------

    def _resolve_symbolic_icon(self, *candidates: str) -> str:
        display = self.get_display() or Gdk.Display.get_default()
        if display is not None:
            theme = Gtk.IconTheme.get_for_display(display)
            for name in candidates:
                if theme.has_icon(name):
                    return name
        return candidates[-1]

    def _build_ui(self) -> None:
        # 1. Native GNOME AdwHeaderBar / GtkHeaderBar (system window buttons only;
        #    zero self-drawn traffic lights, theme switcher lives in Settings).
        use_adw = bool(Adw is not None and isinstance(self, Adw.ApplicationWindow) and hasattr(Adw, "HeaderBar"))
        if use_adw and Adw is not None:
            header: Gtk.Widget = Adw.HeaderBar()
            header.set_show_start_title_buttons(True)
            header.set_show_end_title_buttons(True)
            header.set_title_widget(Adw.WindowTitle.new("Lumen", ""))
        else:
            header = Gtk.HeaderBar()
            header.set_show_title_buttons(True)
            title_lbl = Gtk.Label(label="Lumen")
            title_lbl.add_css_class("title")
            header.set_title_widget(title_lbl)

        self._sidebar_toggle_btn = Gtk.ToggleButton()
        self._sidebar_toggle_btn.set_icon_name(
            self._resolve_symbolic_icon("sidebar-show-symbolic", "view-list-symbolic")
        )
        self._sidebar_toggle_btn.set_active(True)
        self._sidebar_toggle_btn.set_tooltip_text("折叠 / 展开侧栏 (Ctrl+Alt+S)")
        self._sidebar_toggle_btn.update_property([Gtk.AccessibleProperty.LABEL], ["折叠或展开侧栏"])
        self._sidebar_toggle_btn.connect("toggled", self._on_sidebar_toggle_clicked)

        self._orbit_btn = Gtk.Button(label="Orbit")
        self._orbit_btn.set_tooltip_text(f"呼出 Orbit 轨道 ({V15LibraryPrefs.orbit_hotkey()})")
        self._orbit_btn.update_property([Gtk.AccessibleProperty.LABEL], ["呼出 Orbit 轨道"])
        self._orbit_btn.connect("clicked", lambda _b: self._open_orbit())

        header.pack_start(self._sidebar_toggle_btn)
        header.pack_start(self._orbit_btn)

        self._inspector_toggle_btn = Gtk.ToggleButton()
        self._inspector_toggle_btn.set_icon_name(
            self._resolve_symbolic_icon("sidebar-show-right-symbolic", "view-dual-symbolic")
        )
        self._inspector_toggle_btn.set_active(True)
        self._inspector_toggle_btn.set_tooltip_text("折叠 / 展开详情栏 (Ctrl+Alt+I)")
        self._inspector_toggle_btn.update_property([Gtk.AccessibleProperty.LABEL], ["折叠或展开详情栏"])
        self._inspector_toggle_btn.connect("toggled", self._on_inspector_toggle_clicked)

        header.pack_end(self._inspector_toggle_btn)
        self._header_bar = header

        # 2. Sidebar (192px)
        self.sidebar = V15LibrarySidebarView(on_select=self._select_section)

        # 3. Center Workspace Column (AppTop + History OR Settings)
        workspace_col = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=0)
        workspace_col.set_hexpand(True)
        workspace_col.set_vexpand(True)

        self.app_top = V15LibraryAppTopView(
            on_search_changed=self._on_search_changed,
            on_search_escape=self._on_search_escape,
            on_new_clip=self.open_new_clip_dialog,
        )
        workspace_col.append(self.app_top)

        self.history_view = V15LibraryHistoryView(
            on_sort_changed=self._on_sort_changed,
            on_view_mode_changed=self._on_view_mode_changed,
            on_item_clicked=self._on_item_clicked,
            on_item_context_menu=self._on_item_context_menu,
            on_batch_preview=self._preview_selected,
            on_batch_pin=self._toggle_pin_selected,
            on_batch_copy=self._copy_selected,
            on_batch_delete=self._delete_selected,
            on_clear_selection=self._collapse_to_single_selection,
        )
        self.history_view.set_sort_mode(self._sort_mode)
        self.history_view.set_view_mode(self._view_mode)
        workspace_col.append(self.history_view)

        self.settings_view = V15LibrarySettingsView(
            on_toast=lambda msg: self.show_toast(msg),
            on_clear_history=self._confirm_clear_history,
        )
        self.settings_view.set_visible(False)
        workspace_col.append(self.settings_view)

        # 4. Cardless Inspector + 5px Splitter
        self.inspector = V15LibraryInspectorView(
            on_preview=self._preview_selected,
            on_toggle_pin=self._toggle_pin_selected,
            on_delete=self._delete_selected,
            on_copy=self._copy_selected,
            on_copy_literal=self._copy_literal_text,
            on_save_edit=self._save_inline_edit,
            on_batch_preview=self._preview_selected,
            on_batch_pin=self._toggle_pin_selected,
            on_batch_copy=self._copy_selected,
            on_batch_delete=self._delete_selected,
        )

        self.splitter = _V15LibrarySplitterWidget(
            on_drag_begin=lambda: self.three_pane.begin_splitter_drag(),
            on_drag_delta=lambda dx: self.three_pane.update_splitter_drag(dx),
            on_drag_end=lambda: self.three_pane.end_splitter_drag(),
            on_step=lambda dw: self.three_pane.step_inspector_width(dw),
            on_reset=lambda: self.three_pane.reset_inspector_width(),
        )

        self.three_pane = _V15ThreePaneLayout(
            self.sidebar,
            workspace_col,
            self.splitter,
            self.inspector,
            on_width_changed=self._on_layout_width_changed,
        )

        # 5. Root Overlay (ThreePane + floating V15 Toast; STRICTLY ZERO global bottom footer)
        overlay = Gtk.Overlay()
        overlay.set_hexpand(True)
        overlay.set_vexpand(True)
        overlay.set_child(self.three_pane)

        self._toast = V15ToastBannerWidget()
        self._toast.set_halign(Gtk.Align.CENTER)
        self._toast.set_valign(Gtk.Align.END)
        self._toast.set_margin_bottom(22)
        self._toast.on_undo = self._undo_delete
        overlay.add_overlay(self._toast)

        # Initialize clamped search width for default geometry before first allocate
        default_w = float(V15LibTokens.Layout.DEFAULT_WINDOW_WIDTH)
        default_body_w = default_w - V15LibTokens.Layout.SIDEBAR_WIDTH
        default_insp_w = V15LibTokens.Layout.clamped_inspector_width(
            V15LibraryPrefs.saved_inspector_width(),
            default_body_w,
        )
        default_work_w = max(
            V15LibTokens.Layout.CONTENT_MIN_WIDTH,
            default_body_w - V15LibTokens.Layout.SPLITTER_WIDTH - default_insp_w,
        )
        self.app_top.search_box.set_clamped_width(default_w, workspace_width=default_work_w)

        if Adw is not None and isinstance(self, Adw.ApplicationWindow):
            if hasattr(Adw, "ToolbarView"):
                toolbar_view = Adw.ToolbarView()
                toolbar_view.add_top_bar(header)
                toolbar_view.set_content(overlay)
                self.set_content(toolbar_view)
            else:
                shell = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=0)
                shell.append(header)
                shell.append(overlay)
                self.set_content(shell)
        else:
            self.set_titlebar(header)
            self.set_child(overlay)

    # ------------------------------------------------------------------
    # Public API (app.py integration)
    # ------------------------------------------------------------------

    def show_workspace(self) -> None:
        self._store.ensure_configured_from_local()
        if self._store.is_configured and not self._store.has_loaded_initial_items:
            self._store.refresh_all()
        self.present()

    def select_item_by_id(self, item_id: str) -> None:
        if not item_id:
            return
        if self._section.kind == "settings":
            self._select_section(V15LibraryNavSection.all_items())
        # Ensure item is visible (switch to all if filtered out)
        if not any(it.id == item_id for it in self._filtered_items):
            self._search_query = ""
            self.app_top.search_box.set_query("", notify=False)
            self._select_section(V15LibraryNavSection.all_items())
        if any(it.id == item_id for it in self._filtered_items):
            self._selected_ids = {item_id}
            self._primary_id = item_id
            self._anchor_id = item_id
            self._sync_selection_views()
            self.history_view.scroll_to_item(item_id)

    def open_new_clip_dialog(self) -> None:
        if self._active_modal is not None:
            try:
                self._active_modal.present()
                return
            except Exception:
                self._active_modal = None

        dlg = _V15NewTextDialog(
            self,
            is_dark=V15Motion.is_dark_theme(),
            on_submit=self._create_text_clip,
        )
        dlg.connect("destroy", lambda *_: setattr(self, "_active_modal", None))
        self._active_modal = dlg
        dlg.present()

    def shutdown(self) -> None:
        if self._obs_id:
            self._store.remove_observer(self._obs_id)
            self._obs_id = ""
        if self._active_modal is not None:
            try:
                self._active_modal.destroy()
            except Exception:
                pass
            self._active_modal = None

    # ------------------------------------------------------------------
    # Pane Toggles, Theme & Store Reactivity
    # ------------------------------------------------------------------

    def _sync_toggle_button(self, btn: Gtk.ToggleButton, active: bool) -> None:
        self._syncing_header_toggles = True
        try:
            if btn.get_active() != bool(active):
                btn.set_active(bool(active))
        finally:
            self._syncing_header_toggles = False

    def _on_sidebar_toggle_clicked(self, btn: Gtk.ToggleButton) -> None:
        if self._syncing_header_toggles:
            return
        nxt = bool(btn.get_active())
        if nxt != self.three_pane.sidebar_open:
            self.three_pane.set_sidebar_open(nxt, animated=True)

    def _on_inspector_toggle_clicked(self, btn: Gtk.ToggleButton) -> None:
        if self._syncing_header_toggles:
            return
        if self._section.kind == "settings":
            self._sync_toggle_button(btn, False)
            return
        nxt = bool(btn.get_active())
        if nxt != self.three_pane.inspector_open:
            self._inspector_open_before_settings = nxt
            self.three_pane.set_inspector_open(nxt, animated=True)

    def toggle_sidebar(self) -> None:
        nxt = not self.three_pane.sidebar_open
        self.three_pane.set_sidebar_open(nxt, animated=True)
        self._sync_toggle_button(self._sidebar_toggle_btn, nxt)

    def toggle_inspector(self) -> None:
        if self._section.kind == "settings":
            return
        nxt = not self.three_pane.inspector_open
        self._inspector_open_before_settings = nxt
        self.three_pane.set_inspector_open(nxt, animated=True)
        self._sync_toggle_button(self._inspector_toggle_btn, nxt)

    def toggle_theme(self) -> None:
        nxt = "light" if V15Motion.is_dark_theme() else "dark"
        self._store.update_preferences(lambda p: setattr(p, "theme", nxt))

    def _apply_theme(self, is_dark: bool) -> None:
        if is_dark:
            self.add_css_class("v15-dark")
        else:
            self.remove_css_class("v15-dark")

        if Adw is not None:
            try:
                Adw.StyleManager.get_default().set_color_scheme(
                    Adw.ColorScheme.FORCE_DARK if is_dark else Adw.ColorScheme.FORCE_LIGHT
                )
            except Exception:
                pass

        self.sidebar.apply_theme(is_dark)
        self.app_top.apply_theme(is_dark)
        self.history_view.apply_theme(is_dark)
        self.inspector.apply_theme(is_dark)
        self.splitter.apply_theme(is_dark)
        self.settings_view.apply_theme(is_dark)

    def _on_layout_width_changed(self, width: int, workspace_width: int) -> None:
        self.app_top.search_box.set_clamped_width(float(width), workspace_width=float(workspace_width))

    def _on_store_event(self, event: str, payload: object) -> None:
        if event == "preferences":
            self._apply_theme(V15Motion.is_dark_theme())
            self.settings_view.sync_from_store(animated=True)
            self._rebuild_data(preserve_selection=True)
        elif event == "items":
            self._rebuild_data(preserve_selection=True)
            self.settings_view.sync_from_store(animated=False)
        elif event in ("settings", "status", "connection"):
            self.settings_view.sync_from_store(animated=True)
            if event == "settings" and self.on_quick_orbit_position_changed is not None:
                self.on_quick_orbit_position_changed(self._store.settings.quick_orbit_position)
        elif event == "error" and isinstance(payload, str) and payload:
            self.show_toast(payload)

    def show_toast(self, message: str, *, show_undo: bool = False) -> None:
        self._toast.show_message(message, show_undo=show_undo)

    # ------------------------------------------------------------------
    # Navigation, Filtering, Search (Content + Source) & Sorting
    # ------------------------------------------------------------------

    def _select_section(self, section: V15LibraryNavSection) -> None:
        if section == self._section:
            return
        was_settings = self._section.kind == "settings"
        is_settings = section.kind == "settings"
        if not is_settings:
            self._last_non_settings_section = section
        self._section = section

        self.sidebar.set_active_section(section)
        self.app_top.set_section(section)
        self.history_view.set_visible(not is_settings)
        self.settings_view.set_visible(is_settings)
        self._inspector_toggle_btn.set_sensitive(not is_settings)

        if is_settings and not was_settings:
            self._inspector_open_before_settings = self.three_pane.inspector_open
            self.inspector.cancel_edit()
            self.three_pane.set_inspector_open(False, animated=True)
            self._sync_toggle_button(self._inspector_toggle_btn, False)
            self.settings_view.sync_from_store(animated=False)
        elif was_settings and not is_settings:
            self.three_pane.set_inspector_open(self._inspector_open_before_settings, animated=True)
            self._sync_toggle_button(self._inspector_toggle_btn, self._inspector_open_before_settings)

        if not is_settings:
            self._rebuild_data(preserve_selection=True)

    def _on_search_changed(self, query: str) -> None:
        self._search_query = query
        if self._section.kind == "settings" and query.strip():
            self._select_section(self._last_non_settings_section)
            return
        self._rebuild_data(preserve_selection=True)

    def _on_search_escape(self) -> None:
        self.set_focus(None)

    def _on_sort_changed(self, mode: V15LibrarySortMode) -> None:
        self._sort_mode = mode
        V15LibraryPrefs.set_sort_mode(mode)
        self.history_view.set_sort_mode(mode)
        self._rebuild_data(preserve_selection=True)

    def _on_view_mode_changed(self, mode: V15LibraryViewMode) -> None:
        self._view_mode = mode
        V15LibraryPrefs.set_view_mode(mode)
        self.history_view.set_view_mode(mode)

    def _recent_cutoff_ms(self) -> int:
        return int((time.time() - 72 * 3600) * 1000)

    def _matches_section(self, item: ClipboardItem, section: V15LibraryNavSection, cutoff_ms: int) -> bool:
        if section.kind == "all":
            return True
        if section.kind == "pinned":
            return bool(item.pinned)
        if section.kind == "recent":
            return item.timestamp_ms >= cutoff_ms
        if section.kind == "category" and section.category is not None:
            return self._identity.logical_category(item) == section.category
        return True

    def _matches_query(self, item: ClipboardItem, needle: str) -> bool:
        if not needle:
            return True
        ident = self._identity.identity(item)
        src_display = V15SourceAttribution.display_name(item).lower()
        haystacks = (
            (item.effective_text or "").lower(),
            (item.preview or "").lower(),
            (item.display_title or "").lower(),
            " ".join(item.files).lower(),
            (item.source_app or "").lower(),
            src_display,
            ident.display_name.lower(),
            ident.logical_category.label.lower(),
            (ident.language or "").lower(),
        )
        return any(needle in h for h in haystacks if h)

    def _update_sidebar_counts(self, items: list[ClipboardItem], cutoff_ms: int) -> None:
        pinned_count = 0
        recent_count = 0
        cat_counts: dict[LogicalCategory, int] = {cat: 0 for cat in FILTERABLE_LOGICAL_CATEGORIES}
        for it in items:
            if it.pinned:
                pinned_count += 1
            if it.timestamp_ms >= cutoff_ms:
                recent_count += 1
            cat = self._identity.logical_category(it)
            if cat in cat_counts:
                cat_counts[cat] += 1
        self.sidebar.update_counts(
            total_count=len(items),
            pinned_count=pinned_count,
            recent_count=recent_count,
            category_counts=cat_counts,
        )

    def _rebuild_data(self, *, preserve_selection: bool) -> None:
        all_items = list(self._store.items)
        cutoff_ms = self._recent_cutoff_ms()
        self._update_sidebar_counts(all_items, cutoff_ms)

        if self._section.kind == "settings":
            return

        needle = self._search_query.strip().lower()
        filtered = [
            it for it in all_items
            if self._matches_section(it, self._section, cutoff_ms) and self._matches_query(it, needle)
        ]

        if self._sort_mode == V15LibrarySortMode.NEWEST:
            filtered.sort(key=lambda it: it.timestamp_ms, reverse=True)
        elif self._sort_mode == V15LibrarySortMode.OLDEST:
            filtered.sort(key=lambda it: it.timestamp_ms)
        elif self._sort_mode == V15LibrarySortMode.TITLE_ASC:
            filtered.sort(key=lambda it: (it.display_title or "").lower())

        self._filtered_items = filtered
        valid_ids = {it.id for it in filtered}

        if preserve_selection:
            self._selected_ids = {iid for iid in self._selected_ids if iid in valid_ids}
            if self._primary_id not in valid_ids:
                self._primary_id = next(iter(self._selected_ids), None)
        else:
            self._selected_ids.clear()
            self._primary_id = None

        if not self._selected_ids and filtered:
            first_id = filtered[0].id
            self._selected_ids = {first_id}
            self._primary_id = first_id
            self._anchor_id = first_id

        empty_msg = (
            f"未找到与“{self._search_query.strip()}”匹配的记录"
            if needle
            else ("暂无已固定的记录" if self._section.kind == "pinned" else "暂无剪贴板记录")
        )

        self.history_view.set_items(
            filtered,
            section_heading=self._section.section_heading,
            empty_message=empty_msg,
            selected_ids=self._selected_ids,
        )
        self._sync_selection_views()

    def _selected_items_ordered(self) -> list[ClipboardItem]:
        if not self._selected_ids:
            return []
        return [it for it in self._filtered_items if it.id in self._selected_ids]

    def _sync_selection_views(self) -> None:
        sel = self._selected_items_ordered()
        all_pinned = bool(sel) and all(it.pinned for it in sel)
        self.history_view.update_selection(self._selected_ids, all_pinned)
        self.inspector.set_selection(sel)

    # ------------------------------------------------------------------
    # Item Click, Multi-Selection, and Native Context Menu
    # ------------------------------------------------------------------

    def _on_item_clicked(self, item_id: str, modifiers: Gdk.ModifierType, n_press: int) -> None:
        ctrl = bool(modifiers & (Gdk.ModifierType.CONTROL_MASK | Gdk.ModifierType.META_MASK))
        shift = bool(modifiers & Gdk.ModifierType.SHIFT_MASK)

        if shift and self._anchor_id and self._filtered_items:
            ids = [it.id for it in self._filtered_items]
            if self._anchor_id in ids and item_id in ids:
                a = ids.index(self._anchor_id)
                b = ids.index(item_id)
                lo, hi = min(a, b), max(a, b)
                self._selected_ids = set(ids[lo : hi + 1])
                self._primary_id = item_id
            else:
                self._selected_ids = {item_id}
                self._primary_id = item_id
                self._anchor_id = item_id
        elif ctrl:
            if item_id in self._selected_ids:
                if len(self._selected_ids) > 1:
                    self._selected_ids.discard(item_id)
                    if self._primary_id == item_id:
                        self._primary_id = next(iter(self._selected_ids), None)
            else:
                self._selected_ids.add(item_id)
                self._primary_id = item_id
            self._anchor_id = item_id
        else:
            self._selected_ids = {item_id}
            self._primary_id = item_id
            self._anchor_id = item_id

        self._sync_selection_views()

        if n_press == 2 and not ctrl and not shift:
            self._copy_selected()

    def _collapse_to_single_selection(self) -> None:
        if len(self._selected_ids) <= 1:
            return
        keep = self._primary_id if (self._primary_id in self._selected_ids) else next(iter(self._selected_ids), None)
        self._selected_ids = {keep} if keep else set()
        self._primary_id = keep
        self._anchor_id = keep
        self._sync_selection_views()

    def _on_item_context_menu(self, item_id: str, anchor: Gtk.Widget, x: float, y: float) -> None:
        if item_id not in self._selected_ids:
            self._selected_ids = {item_id}
            self._primary_id = item_id
            self._anchor_id = item_id
            self._sync_selection_views()

        sel = self._selected_items_ordered()
        if not sel:
            return

        if self._context_popover is not None:
            try:
                self._context_popover.popdown()
                self._context_popover.unparent()
            except Exception:
                pass
            self._context_popover = None

        multi = len(sel) > 1
        all_pinned = all(it.pinned for it in sel)
        single = sel[0]

        menu = Gio.Menu()
        menu.append("批量复制" if multi else "复制", "ctx.copy")
        menu.append("快速预览 (Space)", "ctx.preview")
        menu.append("取消固定" if all_pinned else "固定", "ctx.pin")
        if (not multi) and single.kind in ("text", "link"):
            menu.append("编辑文本", "ctx.edit")
        menu.append(f"移除所选 ({len(sel)})" if multi else "移除记录", "ctx.delete")

        group = Gio.SimpleActionGroup()
        for name, cb in (
            ("copy", self._copy_selected),
            ("preview", self._preview_selected),
            ("pin", self._toggle_pin_selected),
            ("edit", self._start_edit_selected),
            ("delete", self._delete_selected),
        ):
            act = Gio.SimpleAction.new(name, None)
            act.connect("activate", lambda _a, _p, fn=cb: fn())
            group.add_action(act)
        self.insert_action_group("ctx", group)
        self._context_action_group = group

        pop = Gtk.PopoverMenu.new_from_model(menu)
        pop.set_parent(anchor)
        pop.set_has_arrow(False)
        pop.set_pointing_to(_gdk_rect(int(x), int(y), 1, 1))
        pop.connect("closed", lambda p: GLib.idle_add(self._cleanup_popover, p, priority=GLib.PRIORITY_DEFAULT))
        self._context_popover = pop
        pop.popup()

    def _cleanup_popover(self, pop: Gtk.PopoverMenu) -> bool:
        try:
            pop.unparent()
        except Exception:
            pass
        if self._context_popover is pop:
            self._context_popover = None
        return False

    # ------------------------------------------------------------------
    # Core Clipboard Actions (Copy, Pin, Delete+Undo, Create, Edit, Preview)
    # ------------------------------------------------------------------

    def _open_orbit(self) -> None:
        if self.on_open_orbit is not None:
            self.on_open_orbit()

    def _preview_selected(self) -> None:
        sel = self._selected_items_ordered()
        if not sel:
            return
        preview = V15QuickLookWindow.shared(self.get_application())
        prev_focus = self.get_focus()

        def _restore_focus() -> None:
            if not self.get_visible():
                return
            self.present()
            if prev_focus is not None and prev_focus.get_sensitive() and prev_focus.get_mapped():
                try:
                    prev_focus.grab_focus()
                except Exception:
                    pass

        preview.open_clipboard_items(
            sel,
            initial_id=self._primary_id or sel[0].id,
            source=V15QuickLookSource.LIBRARY,
            owner_window=self,
            on_toast=lambda msg: self.show_toast(msg),
            on_dismiss_restore_focus=_restore_focus,
        )

    def _start_edit_selected(self) -> None:
        if not self.three_pane.inspector_open:
            self.toggle_inspector()
        if self.inspector.can_edit_active():
            self.inspector.toggle_edit_mode()

    def _copy_selected(self) -> None:
        sel = self._selected_items_ordered()
        if not sel:
            return
        if len(sel) == 1:
            item = sel[0]

            def _ok() -> None:
                self.inspector.show_copy_feedback(True)
                self.show_toast("已复制到系统剪贴板")

            def _err(exc: Exception) -> None:
                self.inspector.show_copy_feedback(False)
                self.show_toast(f"复制失败：{exc}")

            self._store.copy_to_os_clipboard(item.id, on_success=_ok, on_error=_err)
            return

        # Batch copy: join text/link items cleanly or copy file paths list
        text_parts = [it.effective_text for it in sel if it.kind in ("text", "link") and it.effective_text]
        if text_parts:
            self._write_text_to_gdk_clipboard("\n\n".join(text_parts))
            self.show_toast(f"已合并复制 {len(text_parts)} 条文本记录")
            return
        file_paths: list[str] = []
        for it in sel:
            file_paths.extend([p for p in it.files if p])
        if file_paths:
            self._write_text_to_gdk_clipboard("\n".join(file_paths))
            self.show_toast(f"已复制 {len(file_paths)} 个文件路径")
            return
        self.show_toast("多选包含不支持合并的二进制项，请单选后复制")

    def _copy_literal_text(self, fmt_name: str, value: str) -> None:
        self._write_text_to_gdk_clipboard(value)
        self.show_toast(f"已复制 {fmt_name}：{value}")

    def _write_text_to_gdk_clipboard(self, text: str) -> None:
        self._store.mark_self_clipboard_write()
        display = self.get_display() or Gdk.Display.get_default()
        if display is not None:
            display.get_clipboard().set(text)

    def _toggle_pin_selected(self) -> None:
        sel = self._selected_items_ordered()
        if not sel:
            return
        target_pinned = not all(it.pinned for it in sel)
        if len(sel) == 1:
            self._store.set_pinned(
                sel[0].id,
                target_pinned,
                on_success=lambda _it: self.show_toast("已固定记录" if target_pinned else "已取消固定"),
            )
        else:
            ids = [it.id for it in sel]
            self._store.batch_set_pinned(
                ids,
                target_pinned,
                on_done=lambda: self.show_toast(
                    f"已固定 {len(ids)} 条记录" if target_pinned else f"已取消固定 {len(ids)} 条记录"
                ),
            )

    def _delete_selected(self) -> None:
        sel = self._selected_items_ordered()
        if not sel:
            return
        # Choose a sensible next focus item before deleting
        sel_set = {it.id for it in sel}
        next_focus: Optional[str] = None
        first_idx = next((i for i, it in enumerate(self._filtered_items) if it.id in sel_set), 0)
        remaining = [it for it in self._filtered_items if it.id not in sel_set]
        if remaining:
            next_focus = remaining[min(first_idx, len(remaining) - 1)].id

        self.inspector.cancel_edit()
        if next_focus:
            self._selected_ids = {next_focus}
            self._primary_id = next_focus
            self._anchor_id = next_focus
        else:
            self._selected_ids.clear()
            self._primary_id = None
            self._anchor_id = None

        if len(sel) == 1:
            item_id = sel[0].id
            self._store.delete_item(
                item_id,
                optimistic=True,
                on_success=lambda: self.show_toast("已移除记录", show_undo=True),
            )
        else:
            ids = [it.id for it in sel]
            self._store.batch_delete(
                ids,
                on_success=lambda n: self.show_toast(f"已移除 {n or len(ids)} 条记录", show_undo=True),
            )

    def _undo_delete(self) -> None:
        if not self._store.can_undo_delete:
            return

        def _ok(restored: ClipboardItem) -> None:
            self.select_item_by_id(restored.id)
            self.show_toast("已恢复记录")

        def _err(exc: Exception) -> None:
            self.show_toast(f"撤销失败：{exc}")

        self._store.undo_last_delete(on_success=_ok, on_error=_err)

    def _create_text_clip(self, text: str) -> None:
        def _ok(created: ClipboardItem) -> None:
            self.select_item_by_id(created.id)
            self.show_toast("已新建剪贴板记录")

        def _err(exc: Exception) -> None:
            self.show_toast(f"新建失败：{exc}")

        self._store.create_text_item(text, on_success=_ok, on_error=_err)

    def _save_inline_edit(self, item_id: str, new_text: str) -> None:
        def _ok(updated: ClipboardItem) -> None:
            self._selected_ids = {updated.id}
            self._primary_id = updated.id
            self._anchor_id = updated.id
            self._rebuild_data(preserve_selection=True)
            self.show_toast("已保存文本修改")

        def _err(exc: Exception) -> None:
            self.show_toast(f"保存失败：{exc}")

        self._store.update_text_item(item_id, new_text, on_success=_ok, on_error=_err)

    def _confirm_clear_history(self) -> None:
        unpinned_ids = [it.id for it in self._store.items if not it.pinned]
        if not unpinned_ids:
            self.show_toast("没有可清理的未固定记录")
            return

        if hasattr(Gtk, "AlertDialog"):
            dlg = Gtk.AlertDialog()
            dlg.set_modal(True)
            dlg.set_message("清空未固定的历史记录？")
            dlg.set_detail(f"将移除 {len(unpinned_ids)} 条未固定记录，已固定的记录将保留。")
            dlg.set_buttons(["取消", "确认清空"])
            dlg.set_cancel_button(0)
            dlg.set_default_button(0)

            def _done(d: Gtk.AlertDialog, res: Gio.AsyncResult) -> None:
                try:
                    choice = d.choose_finish(res)
                except Exception:
                    return
                if choice == 1:
                    self._store.batch_delete(
                        unpinned_ids,
                        on_success=lambda n: self.show_toast(f"已清空 {n or len(unpinned_ids)} 条历史记录"),
                    )

            dlg.choose(self, None, _done)
        else:
            self._store.batch_delete(
                unpinned_ids,
                on_success=lambda n: self.show_toast(f"已清空 {n or len(unpinned_ids)} 条历史记录"),
            )

    # ------------------------------------------------------------------
    # Unified Keyboard Contract
    # ------------------------------------------------------------------

    def _install_keyboard_controller(self) -> None:
        key = Gtk.EventControllerKey.new()
        key.set_propagation_phase(Gtk.PropagationPhase.CAPTURE)
        key.connect("key-pressed", self._on_key_pressed)
        self.add_controller(key)

    def _is_typing_in_text_input(self) -> bool:
        focus = self.get_focus()
        if focus is None:
            return False
        return isinstance(focus, (Gtk.Editable, Gtk.TextView, Gtk.Text))

    def _move_selection(self, delta: int, extend: bool) -> None:
        if not self._filtered_items:
            return
        ids = [it.id for it in self._filtered_items]
        if self._primary_id in ids:
            cur = ids.index(self._primary_id)
            nxt = max(0, min(len(ids) - 1, cur + delta))
        else:
            nxt = 0
        target_id = ids[nxt]

        if extend and self._anchor_id in ids:
            a = ids.index(self._anchor_id)
            lo, hi = min(a, nxt), max(a, nxt)
            self._selected_ids = set(ids[lo : hi + 1])
            self._primary_id = target_id
        else:
            self._selected_ids = {target_id}
            self._primary_id = target_id
            self._anchor_id = target_id

        self._sync_selection_views()
        self.history_view.scroll_to_item(target_id)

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
        typing = self._is_typing_in_text_input()

        # Global modifier shortcuts (work even when search has focus)
        if ctrl and not alt and keyval in (Gdk.KEY_f, Gdk.KEY_F):
            if self._section.kind == "settings":
                self._select_section(self._last_non_settings_section)
            self.app_top.search_box.focus_search()
            return True

        if ctrl and not alt and keyval in (Gdk.KEY_n, Gdk.KEY_N):
            self.open_new_clip_dialog()
            return True

        if ctrl and not alt and keyval == Gdk.KEY_comma:
            self._select_section(V15LibraryNavSection.settings())
            return True

        if ctrl and shift and not alt and keyval in (Gdk.KEY_d, Gdk.KEY_D):
            self.toggle_theme()
            return True

        if ctrl and alt and keyval in (Gdk.KEY_s, Gdk.KEY_S):
            self.toggle_sidebar()
            return True

        if ctrl and alt and keyval in (Gdk.KEY_i, Gdk.KEY_I):
            self.toggle_inspector()
            return True

        if (alt and not ctrl and keyval in (Gdk.KEY_v, Gdk.KEY_V)) or (
            ctrl and shift and keyval in (Gdk.KEY_v, Gdk.KEY_V)
        ):
            self._open_orbit()
            return True

        if ctrl and not alt and not typing and keyval in (Gdk.KEY_a, Gdk.KEY_A):
            if self._section.kind != "settings" and self._filtered_items:
                self._selected_ids = {it.id for it in self._filtered_items}
                if self._primary_id not in self._selected_ids:
                    self._primary_id = self._filtered_items[0].id
                self._sync_selection_views()
                return True

        if ctrl and not alt and not typing and keyval in (Gdk.KEY_z, Gdk.KEY_Z):
            if self._store.can_undo_delete:
                self._undo_delete()
                return True

        # Escape priority chain
        if keyval == Gdk.KEY_Escape:
            ql = V15QuickLookWindow.peek_shared()
            if ql is not None and ql.is_preview_visible:
                ql.close_animated(restore_source_focus=True)
                return True
            if self.inspector.is_editing:
                self.inspector.cancel_edit()
                return True
            if self.app_top.search_box.has_entry_focus() or self._search_query:
                self.app_top.search_box.set_query("", notify=True)
                self.set_focus(None)
                return True
            if len(self._selected_ids) > 1:
                self._collapse_to_single_selection()
                return True
            if self._section.kind == "settings":
                self._select_section(self._last_non_settings_section)
                return True
            return False

        # Never hijack single keys while typing in an input or inline editor
        if typing or self.inspector.is_editing:
            return False

        if keyval == Gdk.KEY_slash and not ctrl and not alt:
            if self._section.kind == "settings":
                self._select_section(self._last_non_settings_section)
            self.app_top.search_box.focus_search()
            return True

        if self._section.kind == "settings":
            return False

        if keyval == Gdk.KEY_space and not ctrl and not alt:
            if self._selected_ids:
                self._preview_selected()
                return True

        if keyval in (Gdk.KEY_Return, Gdk.KEY_KP_Enter) and not ctrl and not alt:
            if self._selected_ids:
                self._copy_selected()
                return True

        if keyval in (Gdk.KEY_Delete, Gdk.KEY_BackSpace) and not ctrl and not alt:
            if self._selected_ids:
                self._delete_selected()
                return True

        step_row = self.history_view.gallery_column_count if self._view_mode == V15LibraryViewMode.GALLERY else 1
        if keyval == Gdk.KEY_Down:
            self._move_selection(step_row, extend=shift)
            return True
        if keyval == Gdk.KEY_Up:
            self._move_selection(-step_row, extend=shift)
            return True
        if keyval == Gdk.KEY_Right and self._view_mode == V15LibraryViewMode.GALLERY:
            self._move_selection(1, extend=shift)
            return True
        if keyval == Gdk.KEY_Left and self._view_mode == V15LibraryViewMode.GALLERY:
            self._move_selection(-1, extend=shift)
            return True
        if keyval == Gdk.KEY_Home and self._filtered_items:
            first_id = self._filtered_items[0].id
            self._selected_ids = {first_id}
            self._primary_id = first_id
            self._anchor_id = first_id
            self._sync_selection_views()
            self.history_view.scroll_to_item(first_id)
            return True
        if keyval == Gdk.KEY_End and self._filtered_items:
            last_id = self._filtered_items[-1].id
            self._selected_ids = {last_id}
            self._primary_id = last_id
            self._anchor_id = last_id
            self._sync_selection_views()
            self.history_view.scroll_to_item(last_id)
            return True

        return False
