"""V15 Native Library App-Top header, clamp-width Search, 52px List rows, Gallery cards, and Batch Bar.

Implements `docs/architecture/lumen-v15-exact-tokens.md`, `paste-lumen-v15.html`, and `README-Lumen-V15.md`:
- `.native-search`: `height: 32px`, `width: clamp(140px, 19%, 285px)`, `radius: 8px`, `/` shortcut pill.
- `.native-row`: `height: 52px`, `padding: 6 9`, `gap: 7`, `radius: 8px`, selected gradient
  `linear-gradient(105deg, #8295e529, #8194e119)` + `1px solid #8194e145`, ZERO left colored bar.
- Time grouping headers (`今天` / `昨天` / `本周` / `更早`) when sorted by time, plus Gallery view
  (`170px` cards, `11px` gap, `10px` radius) and inline multi-select Batch Bar above rows.
"""

from __future__ import annotations

import datetime as dt
import os
from typing import Callable, Optional

from gi.repository import Graphene, Pango

from ..api import ClipboardStore
from ..capabilities import Gdk, GLib, Gtk
from ..models import ClipboardItem, decode_data_url_texture, format_link_host, texture_from_bytes
from ..preview_registry import BoundedPreviewCache
from .glyphs import V15GlyphWidget, V15Glyphs
from .identity import ContentFamily, ContentIdentity, V15ContentIdentityRegistry, V15SourceAttribution
from .library_tokens import (
    V15LibGlyphs,
    V15LibIconButton,
    V15LibTokens,
    V15LibraryNavSection,
    V15LibrarySortMode,
    V15LibraryViewMode,
)
from .materials import append_rounded_border, append_rounded_shadow, css_gradient_points, make_rounded_rect
from .orbit_rail import highlight_code_pango_markup
from .tokens import ColorRGBA, V15Color, V15Motion, make_gsk_stop


# ---------------------------------------------------------------------------
# Helpers: Time Group Bucket & Thumbnail Widget
# ---------------------------------------------------------------------------


def _time_group_label(item: ClipboardItem, now: dt.datetime) -> str:
    ts = item.timestamp_ms
    if ts <= 0:
        return "更早"
    d = dt.datetime.fromtimestamp(ts / 1000.0)
    today = now.date()
    delta = (today - d.date()).days
    if delta <= 0:
        return "今天"
    if delta == 1:
        return "昨天"
    if delta < 7:
        return "本周"
    return "更早"


class _V15RowThumbWidget(Gtk.Widget):
    """28×28 rounded thumbnail: image preview, color swatch, or crisp V14/V15 semantic glyph."""

    def __init__(self, size: int = 28, radius: float = 6.0) -> None:
        super().__init__()
        self._size = int(size)
        self._radius = float(radius)
        self._is_dark = V15Motion.is_dark_theme()
        self._identity: Optional[ContentIdentity] = None
        self._swatch: Optional[ColorRGBA] = None
        self._texture: Optional[Gdk.Texture] = None
        self.set_size_request(self._size, self._size)
        self.set_halign(Gtk.Align.CENTER)
        self.set_valign(Gtk.Align.CENTER)
        self.set_can_target(False)

    def bind(self, item: ClipboardItem, identity: ContentIdentity, is_dark: bool) -> None:
        self._is_dark = bool(is_dark)
        self._identity = identity
        self._swatch = None
        self._texture = None

        if identity.family == ContentFamily.COLOR:
            self._swatch = V15Color.parse_any(item.effective_text)
        elif identity.family == ContentFamily.IMAGE or item.kind == "image":
            cache = BoundedPreviewCache.shared()
            key = f"clip:{item.id}"
            tex = cache.image(key)
            if tex is None and item.thumbnail_data_url:
                tex = decode_data_url_texture(item.thumbnail_data_url)
                if tex is not None:
                    cache.store_image(key, tex)
            if tex is None and item.primary_file_path and os.path.isfile(item.primary_file_path):
                try:
                    tex = Gdk.Texture.new_from_filename(item.primary_file_path)
                    cache.store_image(key, tex)
                except Exception:
                    tex = None
            self._texture = tex
        self.queue_draw()

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 4.0 or h < 4.0:
            return
        rr = make_rounded_rect(0.0, 0.0, w, h, self._radius)
        rect = Graphene.Rect().init(0.0, 0.0, w, h)
        snapshot.push_rounded_clip(rr)

        if self._swatch is not None:
            snapshot.append_color(self._swatch.to_gdk(), rect)
        elif self._texture is not None:
            # Cover-crop image inside thumbnail well
            tw = max(1.0, float(self._texture.get_width()))
            th = max(1.0, float(self._texture.get_height()))
            sc = max(w / tw, h / th)
            dw, dh = tw * sc, th * sc
            dx, dy = (w - dw) * 0.5, (h - dh) * 0.5
            snapshot.append_texture(self._texture, Graphene.Rect().init(dx, dy, dw, dh))
        else:
            tint = self._identity.tint_color(self._is_dark) if self._identity else V15Color.hex("#8598bb")
            bg = tint.with_alpha(0.12 if not self._is_dark else 0.16)
            snapshot.append_color(bg.to_gdk(), rect)
            if self._identity is not None:
                gs = min(w - 6.0, V15LibTokens.History.ROW_THUMB_ICON_SIZE)
                snapshot.save()
                snapshot.translate(Graphene.Point().init((w - gs) * 0.5, (h - gs) * 0.5))
                V15Glyphs.append_identity(
                    snapshot,
                    self._identity,
                    size=gs,
                    is_dark=self._is_dark,
                    pango_ctx=self.get_pango_context(),
                )
                snapshot.restore()

        snapshot.pop()
        border_c = V15Color.hex("#ffffff18") if self._is_dark else V15Color.hex("#8498b528")
        append_rounded_border(snapshot, 0.0, 0.0, w, h, self._radius, 1.0, border_c)


class _V15MiniSourceIcon(Gtk.Widget):
    """16×16 rounded application source icon (or quiet fallback badge)."""

    def __init__(self) -> None:
        super().__init__()
        self._paintable: Optional[Gdk.Paintable] = None
        self.set_size_request(16, 16)
        self.set_halign(Gtk.Align.CENTER)
        self.set_valign(Gtk.Align.CENTER)
        self.set_can_target(False)

    def set_paintable(self, paintable: Optional[Gdk.Paintable]) -> None:
        self._paintable = paintable
        self.queue_draw()

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 2.0 or h < 2.0:
            return
        rr = make_rounded_rect(0.0, 0.0, w, h, 4.0)
        snapshot.push_rounded_clip(rr)
        if self._paintable is not None:
            self._paintable.snapshot(snapshot, w, h)
        else:
            snapshot.append_color(V15Color.hex("#8a9ab528").to_gdk(), Graphene.Rect().init(0.0, 0.0, w, h))
            snapshot.save()
            snapshot.translate(Graphene.Point().init((w - 10.0) * 0.5, (h - 10.0) * 0.5))
            V15Glyphs.append_action(snapshot, "more", size=10.0, color=V15Color.hex("#7d8ea8"), stroke_width=1.75)
            snapshot.restore()
        snapshot.pop()


# ---------------------------------------------------------------------------
# Search Box (.native-search: height 32, width clamp(140px, 19%, 285px))
# ---------------------------------------------------------------------------


class V15LibrarySearchBox(Gtk.Widget):
    """Exact `.native-search` container (`height: 32`, `width: clamp(140, 19%, 285)`, `radius: 8`)."""

    def __init__(
        self,
        on_query_changed: Optional[Callable[[str], None]] = None,
        on_escape: Optional[Callable[[], None]] = None,
    ) -> None:
        super().__init__()
        self._target_width: int = int(V15LibTokens.Toolbar.SEARCH_MIN_WIDTH)
        self.set_size_request(self._target_width, int(V15LibTokens.Toolbar.SEARCH_HEIGHT))
        self.set_valign(Gtk.Align.CENTER)
        self.set_hexpand(False)
        self.set_vexpand(False)
        self.set_overflow(Gtk.Overflow.VISIBLE)

        self.on_query_changed = on_query_changed
        self.on_escape = on_escape
        self._is_dark = V15Motion.is_dark_theme()
        self._is_focused = False
        self._suppress_change = False

        row = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=int(V15LibTokens.Toolbar.SEARCH_GAP))
        row.set_margin_start(int(V15LibTokens.Toolbar.SEARCH_PADDING_H))
        row.set_margin_end(int(V15LibTokens.Toolbar.SEARCH_PADDING_H))
        row.set_valign(Gtk.Align.CENTER)
        row.set_hexpand(True)

        self._icon = V15GlyphWidget(size=14.0, action_name="search", color=V15LibTokens.LIGHT.search_icon_color)
        row.append(self._icon)

        self.entry = Gtk.Entry()
        self.entry.add_css_class("v15-lib-search-entry")
        self.entry.set_placeholder_text("搜索剪贴板…")
        self.entry.set_width_chars(4)
        self.entry.set_max_width_chars(24)
        self.entry.set_hexpand(True)
        self.entry.set_has_frame(False)
        self.entry.connect("changed", self._on_changed)
        self.entry.connect("notify::has-focus", self._on_focus_changed)
        key = Gtk.EventControllerKey.new()
        key.connect("key-pressed", self._on_entry_key)
        self.entry.add_controller(key)
        row.append(self.entry)

        self._clear_btn = V15LibIconButton(
            "close",
            size=20,
            glyph_size=11.0,
            radius=5.0,
            tooltip="清除搜索",
            on_click=lambda: self.set_query("", notify=True),
        )
        self._clear_btn.set_visible(False)
        row.append(self._clear_btn)

        self._kbd = Gtk.Label(label="/")
        self._kbd.add_css_class("v15-lib-kbd")
        self._kbd.set_valign(Gtk.Align.CENTER)
        row.append(self._kbd)

        self._row = row
        self._row.set_parent(self)
        self.apply_theme(self._is_dark)

    def do_dispose(self) -> None:
        if self._row is not None:
            self._row.unparent()
            self._row = None  # type: ignore[assignment]
        Gtk.Widget.do_dispose(self)

    def do_measure(self, orientation: Gtk.Orientation, for_size: int) -> tuple[int, int, int, int]:
        h = int(V15LibTokens.Toolbar.SEARCH_HEIGHT)
        if orientation == Gtk.Orientation.HORIZONTAL:
            min_w = int(V15LibTokens.Toolbar.SEARCH_MIN_WIDTH)
            nat_w = max(min_w, int(self._target_width))
            return (min_w, nat_w, -1, -1)
        return (h, h, -1, -1)

    def do_size_allocate(self, width: int, height: int, baseline: int) -> None:
        if self._row is not None and width > 0 and height > 0:
            self._row.measure(Gtk.Orientation.HORIZONTAL, height)
            self._row.measure(Gtk.Orientation.VERTICAL, width)
            self._row.allocate(width, height, baseline, None)

    def set_clamped_width(self, window_width: float, workspace_width: Optional[float] = None) -> None:
        w = int(V15LibTokens.Toolbar.search_width(window_width, workspace_width=workspace_width))
        if w != self._target_width:
            self._target_width = w
            self.set_size_request(w, int(V15LibTokens.Toolbar.SEARCH_HEIGHT))
            self.queue_resize()

    def focus_search(self) -> None:
        self.entry.grab_focus()
        self.entry.select_region(0, -1)

    def has_entry_focus(self) -> bool:
        return bool(self.entry.has_focus())

    def set_query(self, query: str, notify: bool = False) -> None:
        self._suppress_change = not notify
        try:
            if self.entry.get_text() != query:
                self.entry.set_text(query)
        finally:
            self._suppress_change = False
        self._update_trailing()

    def apply_theme(self, is_dark: bool) -> None:
        self._is_dark = bool(is_dark)
        p = V15LibTokens.palette(self._is_dark)
        self._icon.set_action("search", p.search_icon_color, stroke_width=1.65)
        self._clear_btn.apply_theme(self._is_dark)
        self.queue_draw()

    def _update_trailing(self) -> None:
        has_text = bool(self.entry.get_text())
        self._clear_btn.set_visible(has_text)
        self._kbd.set_visible((not has_text) and (not self._is_focused))

    def _on_changed(self, _entry: Gtk.Entry) -> None:
        self._update_trailing()
        if not self._suppress_change and self.on_query_changed is not None:
            self.on_query_changed(self.entry.get_text())

    def _on_focus_changed(self, *_args: object) -> None:
        self._is_focused = bool(self.entry.has_focus())
        self._update_trailing()
        self.queue_draw()

    def _on_entry_key(self, _ctrl: Gtk.EventControllerKey, keyval: int, _kc: int, _state: Gdk.ModifierType) -> bool:
        if keyval == Gdk.KEY_Escape:
            if self.entry.get_text():
                self.set_query("", notify=True)
            elif self.on_escape is not None:
                self.on_escape()
            return True
        return False

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 10.0 or h < 10.0:
            return
        tb = V15LibTokens.Toolbar
        p = V15LibTokens.palette(self._is_dark)
        r = tb.SEARCH_CORNER_RADIUS

        if self._is_focused:
            append_rounded_border(snapshot, -1.5, -1.5, w + 3.0, h + 3.0, r + 1.5, 2.0, tb.SEARCH_FOCUS_RING)

        rr = make_rounded_rect(0.0, 0.0, w, h, r)
        snapshot.push_rounded_clip(rr)
        snapshot.append_color(p.search_bg.to_gdk(), Graphene.Rect().init(0.0, 0.0, w, h))
        snapshot.pop()

        border_c = tb.SEARCH_FOCUS_BORDER if self._is_focused else p.search_border
        append_rounded_border(snapshot, 0.0, 0.0, w, h, r, 1.0, border_c)

        if self._row is not None:
            self.snapshot_child(self._row, snapshot)


# ---------------------------------------------------------------------------
# App-Top Header (.app-top)
# ---------------------------------------------------------------------------


class V15LibraryAppTopView(Gtk.Box):
    """Workspace page header: title + subtitle on left; 32px clamp Search + New Record CTA on right."""

    def __init__(
        self,
        on_search_changed: Optional[Callable[[str], None]] = None,
        on_search_escape: Optional[Callable[[], None]] = None,
        on_new_clip: Optional[Callable[[], None]] = None,
    ) -> None:
        super().__init__(orientation=Gtk.Orientation.HORIZONTAL, spacing=int(V15LibTokens.Toolbar.GAP))
        tb = V15LibTokens.Toolbar
        self.set_margin_top(int(tb.PADDING_TOP))
        self.set_margin_bottom(int(tb.PADDING_BOTTOM))
        self.set_margin_start(int(tb.PADDING_LEFT))
        self.set_margin_end(int(tb.PADDING_RIGHT))
        self.set_hexpand(True)
        self.set_vexpand(False)

        self.on_new_clip = on_new_clip

        title_col = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=int(tb.SUB_MARGIN_TOP))
        title_col.set_size_request(156, -1)
        title_col.set_hexpand(True)
        title_col.set_valign(Gtk.Align.CENTER)

        self._title_lbl = Gtk.Label(label="剪贴板历史")
        self._title_lbl.add_css_class("v15-lib-page-title")
        self._title_lbl.set_xalign(0.0)
        self._title_lbl.set_single_line_mode(True)
        self._title_lbl.set_ellipsize(Pango.EllipsizeMode.NONE)

        self._sub_lbl = Gtk.Label(label="所有灵感，触手可及。")
        self._sub_lbl.add_css_class("v15-lib-page-sub")
        self._sub_lbl.set_xalign(0.0)
        self._sub_lbl.set_single_line_mode(True)
        self._sub_lbl.set_ellipsize(Pango.EllipsizeMode.NONE)

        title_col.append(self._title_lbl)
        title_col.append(self._sub_lbl)
        self.append(title_col)

        self._actions_box = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=int(tb.ACTIONS_GAP))
        self._actions_box.set_hexpand(False)
        self._actions_box.set_valign(Gtk.Align.CENTER)

        self.search_box = V15LibrarySearchBox(on_query_changed=on_search_changed, on_escape=on_search_escape)
        self._actions_box.append(self.search_box)

        self._new_btn = Gtk.Button()
        self._new_btn.add_css_class("v15-lib-primary-btn")
        self._new_btn.set_hexpand(False)
        self._new_btn.set_tooltip_text("新建文本记录 (Ctrl+N)")
        btn_row = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=int(tb.PRIMARY_GAP))
        btn_row.set_valign(Gtk.Align.CENTER)
        btn_row.append(
            V15GlyphWidget(size=tb.PRIMARY_GLYPH_SIZE, action_name="plus", color=ColorRGBA(1.0, 1.0, 1.0, 1.0), stroke_width=1.85)
        )
        new_lbl = Gtk.Label(label="新建记录")
        new_lbl.set_single_line_mode(True)
        btn_row.append(new_lbl)
        self._new_btn.set_child(btn_row)
        self._new_btn.connect("clicked", lambda _b: self.on_new_clip() if self.on_new_clip else None)
        self._actions_box.append(self._new_btn)

        self.append(self._actions_box)

    def set_section(self, section: V15LibraryNavSection) -> None:
        self._title_lbl.set_text(section.page_title)
        self._sub_lbl.set_text(section.page_subtitle)
        self._actions_box.set_visible(section.kind != "settings")

    def apply_theme(self, is_dark: bool) -> None:
        self.search_box.apply_theme(is_dark)


# ---------------------------------------------------------------------------
# Section Head (.section-head + .viewtools) & Inline Batch Bar
# ---------------------------------------------------------------------------


class V15LibrarySectionHeadView(Gtk.Box):
    def __init__(
        self,
        on_sort_changed: Optional[Callable[[V15LibrarySortMode], None]] = None,
        on_view_mode_changed: Optional[Callable[[V15LibraryViewMode], None]] = None,
    ) -> None:
        super().__init__(orientation=Gtk.Orientation.HORIZONTAL, spacing=8)
        self.set_margin_start(15)
        self.set_margin_end(15)
        self.set_margin_bottom(int(V15LibTokens.Toolbar.SECTION_HEAD_MARGIN_BOTTOM))
        self.set_size_request(-1, int(V15LibTokens.Toolbar.SECTION_HEAD_HEIGHT))
        self.set_hexpand(True)

        self.on_sort_changed = on_sort_changed
        self.on_view_mode_changed = on_view_mode_changed
        self._sort_modes = list(V15LibrarySortMode)
        self._suppress_sort = False

        self._heading_lbl = Gtk.Label(label="全部内容")
        self._heading_lbl.add_css_class("v15-lib-section-title")
        self._heading_lbl.set_xalign(0.0)
        self._heading_lbl.set_valign(Gtk.Align.CENTER)

        self._count_lbl = Gtk.Label(label="0 条")
        self._count_lbl.add_css_class("v15-lib-muted")
        self._count_lbl.set_valign(Gtk.Align.CENTER)

        spacer = Gtk.Box()
        spacer.set_hexpand(True)

        self._sort_dd = Gtk.DropDown.new_from_strings([m.label for m in self._sort_modes])
        self._sort_dd.add_css_class("v15-lib-sort-dd")
        self._sort_dd.set_valign(Gtk.Align.CENTER)
        self._sort_dd.connect("notify::selected", self._on_sort_selected)

        tb = V15LibTokens.Toolbar
        self._grid_btn = V15LibIconButton(
            "grid",
            size=int(tb.VIEW_TOOLS_BTN_SIZE),
            glyph_size=tb.VIEW_TOOLS_GLYPH_SIZE,
            radius=tb.VIEW_TOOLS_BTN_RADIUS,
            tooltip="卡片视图",
            is_pill_segment=True,
            on_click=lambda: self.on_view_mode_changed(V15LibraryViewMode.GALLERY) if self.on_view_mode_changed else None,
        )
        self._list_btn = V15LibIconButton(
            "list",
            size=int(tb.VIEW_TOOLS_BTN_SIZE),
            glyph_size=tb.VIEW_TOOLS_GLYPH_SIZE,
            radius=tb.VIEW_TOOLS_BTN_RADIUS,
            tooltip="列表视图",
            is_pill_segment=True,
            on_click=lambda: self.on_view_mode_changed(V15LibraryViewMode.LIST) if self.on_view_mode_changed else None,
        )

        self.append(self._heading_lbl)
        self.append(self._count_lbl)
        self.append(spacer)
        self.append(self._sort_dd)
        self.append(self._grid_btn)
        self.append(self._list_btn)

    def configure(self, heading: str, count: int) -> None:
        self._heading_lbl.set_text(heading)
        self._count_lbl.set_text(f"{count} 条")

    def set_sort_mode(self, mode: V15LibrarySortMode) -> None:
        self._suppress_sort = True
        try:
            if mode in self._sort_modes:
                self._sort_dd.set_selected(self._sort_modes.index(mode))
        finally:
            self._suppress_sort = False

    def set_view_mode(self, mode: V15LibraryViewMode) -> None:
        self._grid_btn.set_active(mode == V15LibraryViewMode.GALLERY)
        self._list_btn.set_active(mode == V15LibraryViewMode.LIST)

    def apply_theme(self, is_dark: bool) -> None:
        self._grid_btn.apply_theme(is_dark)
        self._list_btn.apply_theme(is_dark)

    def _on_sort_selected(self, *_args: object) -> None:
        if self._suppress_sort:
            return
        idx = int(self._sort_dd.get_selected())
        if 0 <= idx < len(self._sort_modes) and self.on_sort_changed is not None:
            self.on_sort_changed(self._sort_modes[idx])


class V15LibraryBatchBarView(Gtk.Widget):
    """Compact inline multi-selection bar above rows when > 1 item is selected (never overlays rows)."""

    def __init__(
        self,
        on_preview: Optional[Callable[[], None]] = None,
        on_toggle_pin: Optional[Callable[[], None]] = None,
        on_batch_copy: Optional[Callable[[], None]] = None,
        on_delete: Optional[Callable[[], None]] = None,
        on_clear: Optional[Callable[[], None]] = None,
    ) -> None:
        super().__init__()
        self.set_layout_manager(Gtk.BinLayout())
        self.set_margin_start(15)
        self.set_margin_end(15)
        self.set_margin_bottom(8)
        self.set_size_request(-1, 36)
        self.set_visible(False)

        self._is_dark = V15Motion.is_dark_theme()

        row = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=6)
        row.set_margin_start(12)
        row.set_margin_end(8)
        row.set_valign(Gtk.Align.CENTER)

        self._count_lbl = Gtk.Label(label="已选择 0 项")
        self._count_lbl.set_xalign(0.0)
        self._count_lbl.set_hexpand(True)
        row.append(self._count_lbl)

        self._preview_btn = Gtk.Button(label="预览")
        self._preview_btn.add_css_class("v15-lib-secondary-btn")
        self._preview_btn.connect("clicked", lambda _b: on_preview() if on_preview else None)

        self._pin_btn = Gtk.Button(label="固定")
        self._pin_btn.add_css_class("v15-lib-secondary-btn")
        self._pin_btn.connect("clicked", lambda _b: on_toggle_pin() if on_toggle_pin else None)

        self._copy_btn = Gtk.Button(label="复制")
        self._copy_btn.add_css_class("v15-lib-secondary-btn")
        self._copy_btn.connect("clicked", lambda _b: on_batch_copy() if on_batch_copy else None)

        self._del_btn = Gtk.Button(label="移除")
        self._del_btn.add_css_class("v15-lib-danger-btn")
        self._del_btn.connect("clicked", lambda _b: on_delete() if on_delete else None)

        self._clear_btn = V15LibIconButton("close", size=24, glyph_size=12.0, radius=6.0, tooltip="取消多选", on_click=on_clear)

        for w in (self._preview_btn, self._pin_btn, self._copy_btn, self._del_btn, self._clear_btn):
            row.append(w)

        self._row = row
        self._row.set_parent(self)

    def do_dispose(self) -> None:
        if self._row is not None:
            self._row.unparent()
            self._row = None  # type: ignore[assignment]
        Gtk.Widget.do_dispose(self)

    def configure(self, count: int, all_pinned: bool) -> None:
        self.set_visible(count > 1)
        if count > 1:
            self._count_lbl.set_text(f"已选择 {count} 项")
            self._pin_btn.set_label("取消固定" if all_pinned else "固定")

    def apply_theme(self, is_dark: bool) -> None:
        self._is_dark = bool(is_dark)
        self._clear_btn.apply_theme(self._is_dark)
        self.queue_draw()

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 10.0 or h < 10.0:
            return
        p = V15LibTokens.palette(self._is_dark)
        rr = make_rounded_rect(0.0, 0.0, w, h, 9.0)
        snapshot.push_rounded_clip(rr)
        snapshot.append_color(p.panel.to_gdk(), Graphene.Rect().init(0.0, 0.0, w, h))
        snapshot.pop()
        append_rounded_border(snapshot, 0.0, 0.0, w, h, 9.0, 1.0, p.line)
        if self._row is not None:
            self.snapshot_child(self._row, snapshot)


# ---------------------------------------------------------------------------
# 52px List Row (.native-row — 105deg selected gradient, ZERO left bar)
# ---------------------------------------------------------------------------


class _V15LibraryListRow(Gtk.Widget):
    """Exact 52px Native Library row with 105deg selected gradient and zero left accent bar."""

    def __init__(
        self,
        item: ClipboardItem,
        *,
        is_dark: bool,
        on_click: Optional[Callable[[str, Gdk.ModifierType, int], None]] = None,
        on_context_menu: Optional[Callable[[str, Gtk.Widget, float, float], None]] = None,
    ) -> None:
        super().__init__()
        self.set_layout_manager(Gtk.BinLayout())
        self.set_size_request(-1, int(V15LibTokens.History.ROW_HEIGHT))
        self.set_hexpand(True)
        self.set_vexpand(False)
        self.set_accessible_role(Gtk.AccessibleRole.LIST_ITEM)

        self.item = item
        self.item_id = item.id
        self.identity = V15ContentIdentityRegistry.shared().identity(item)
        self._is_dark = bool(is_dark)
        self._is_selected = False
        self._is_hovered = False

        self.on_click = on_click
        self.on_context_menu = on_context_menu

        h = V15LibTokens.History
        row = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=int(h.ROW_GAP))
        row.set_margin_top(int(h.ROW_PADDING_V))
        row.set_margin_bottom(int(h.ROW_PADDING_V))
        row.set_margin_start(int(h.ROW_PADDING_H))
        row.set_margin_end(int(h.ROW_PADDING_H))
        row.set_valign(Gtk.Align.CENTER)
        row.set_hexpand(True)

        self._thumb = _V15RowThumbWidget(size=int(h.ROW_THUMB_SIZE), radius=h.ROW_THUMB_CORNER_RADIUS)
        row.append(self._thumb)

        text_col = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=2)
        text_col.set_hexpand(True)
        text_col.set_valign(Gtk.Align.CENTER)

        self._title_lbl = Gtk.Label(label="")
        self._title_lbl.add_css_class("v15-lib-row-title")
        self._title_lbl.set_xalign(0.0)
        self._title_lbl.set_single_line_mode(True)
        self._title_lbl.set_ellipsize(Pango.EllipsizeMode.END)

        self._sub_lbl = Gtk.Label(label="")
        self._sub_lbl.add_css_class("v15-lib-row-sub")
        self._sub_lbl.set_xalign(0.0)
        self._sub_lbl.set_single_line_mode(True)
        self._sub_lbl.set_ellipsize(Pango.EllipsizeMode.END)

        text_col.append(self._title_lbl)
        text_col.append(self._sub_lbl)
        row.append(text_col)

        # Compact source column (hides text cleanly on narrow list widths < 440px)
        self._source_box = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=5)
        self._source_box.set_valign(Gtk.Align.CENTER)
        self._source_icon = _V15MiniSourceIcon()
        self._source_lbl = Gtk.Label(label="")
        self._source_lbl.add_css_class("v15-lib-row-sub")
        self._source_lbl.set_single_line_mode(True)
        self._source_lbl.set_ellipsize(Pango.EllipsizeMode.END)
        self._source_lbl.set_max_width_chars(12)
        self._source_box.append(self._source_icon)
        self._source_box.append(self._source_lbl)
        row.append(self._source_box)

        # Pin + right-aligned tabular time
        end_col = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=5)
        end_col.set_valign(Gtk.Align.CENTER)
        self._pin_glyph = V15GlyphWidget(size=12.0, action_name="pin", color=V15LibTokens.LIGHT.accent)
        self._time_lbl = Gtk.Label(label="")
        self._time_lbl.add_css_class("v15-lib-row-time")
        self._time_lbl.set_xalign(1.0)
        self._time_lbl.set_single_line_mode(True)
        end_col.append(self._pin_glyph)
        end_col.append(self._time_lbl)
        row.append(end_col)

        self._row = row
        self._row.set_parent(self)

        motion = Gtk.EventControllerMotion.new()
        motion.connect("enter", self._on_enter)
        motion.connect("leave", self._on_leave)
        self.add_controller(motion)

        click = Gtk.GestureClick.new()
        click.set_button(1)
        click.connect("pressed", self._on_left_pressed)
        self.add_controller(click)

        rclick = Gtk.GestureClick.new()
        rclick.set_button(3)
        rclick.connect("pressed", self._on_right_pressed)
        self.add_controller(rclick)

        self._narrow_source = False
        self._narrow_idle_id = 0

        self.bind(item, is_dark=self._is_dark)

    def do_dispose(self) -> None:
        if self._narrow_idle_id:
            try:
                GLib.source_remove(self._narrow_idle_id)
            except Exception:
                pass
            self._narrow_idle_id = 0
        if self._row is not None:
            self._row.unparent()
            self._row = None  # type: ignore[assignment]
        Gtk.Widget.do_dispose(self)

    def _apply_narrow_source(self) -> bool:
        self._narrow_idle_id = 0
        if self._row is not None:
            self._source_lbl.set_visible(not self._narrow_source)
        return False

    def do_size_allocate(self, width: int, height: int, baseline: int) -> None:
        narrow = width < int(V15LibTokens.History.ROW_NARROW_SOURCE_COLLAPSE_WIDTH)
        if narrow != self._narrow_source:
            self._narrow_source = narrow
            if not self._narrow_idle_id:
                self._narrow_idle_id = GLib.idle_add(self._apply_narrow_source, priority=GLib.PRIORITY_DEFAULT)
        if self._row is not None:
            self._row.allocate(width, height, baseline, None)

    def bind(self, item: ClipboardItem, *, is_dark: bool) -> None:
        self.item = item
        self.item_id = item.id
        self.identity = V15ContentIdentityRegistry.shared().identity(item)
        self._is_dark = bool(is_dark)

        self._thumb.bind(item, self.identity, self._is_dark)

        title = self._extract_title(item, self.identity)
        subtitle = self._extract_subtitle(item, self.identity)
        self._title_lbl.set_text(title)
        self._sub_lbl.set_text(subtitle)

        show_src = V15Motion.source_visible()
        self._source_box.set_visible(show_src)
        if show_src:
            src_name = V15SourceAttribution.display_name(item)
            self._source_lbl.set_text(src_name)
            self._source_box.set_tooltip_text(f"来源：{src_name}")
            gicon = V15SourceAttribution.system_icon(item)
            paint = (
                V15SourceAttribution.resolve_icon_paintable(gicon, 16, self.get_scale_factor())
                if gicon is not None
                else None
            )
            self._source_icon.set_paintable(paint)

        p = V15LibTokens.palette(self._is_dark)
        self._pin_glyph.set_action("pin", p.accent, stroke_width=1.7)
        self._pin_glyph.set_visible(bool(item.pinned))
        self._time_lbl.set_text(item.relative_time)
        self.queue_draw()

    @staticmethod
    def _extract_title(item: ClipboardItem, ident: ContentIdentity) -> str:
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
            first_line = txt.splitlines()[0].strip()
            if first_line:
                return first_line[:96]
        return item.display_title or ident.display_name

    @staticmethod
    def _extract_subtitle(item: ClipboardItem, ident: ContentIdentity) -> str:
        if item.kind == "image":
            fmt = item.mime.split("/")[-1].upper() if item.mime.startswith("image/") else ident.display_name
            if item.byte_size > 0:
                return f"{fmt} · {item.formatted_size}"
            if item.width > 0 and item.height > 0:
                return f"{fmt} · {item.width} × {item.height}"
            return ident.display_name
        if ident.family == ContentFamily.LINK or item.kind == "link":
            host = format_link_host(item.effective_text or item.preview, assume_scheme=True)
            if host:
                return f"{ident.display_name} · {host}"
            return ident.display_name
        if item.files:
            size_str = item.formatted_size if item.byte_size > 0 else "未知"
            return f"{ident.display_name} · {size_str}"
        txt = (item.effective_text or item.preview or "").strip()
        lines = [ln.strip() for ln in txt.splitlines() if ln.strip()]
        if len(lines) > 1:
            return f"{ident.display_name} · {lines[1][:84]}"
        size_str = f"{len(txt)} 字符" if txt else ident.display_name
        return f"{ident.display_name} · {size_str}"

    def set_selected(self, selected: bool) -> None:
        if self._is_selected != bool(selected):
            self._is_selected = bool(selected)
            self.queue_draw()

    def apply_theme(self, is_dark: bool) -> None:
        self.bind(self.item, is_dark=is_dark)

    def _on_enter(self, *_args: object) -> None:
        self._is_hovered = True
        self.queue_draw()

    def _on_leave(self, *_args: object) -> None:
        self._is_hovered = False
        self.queue_draw()

    def _on_left_pressed(self, gesture: Gtk.GestureClick, n_press: int, _x: float, _y: float) -> None:
        state = gesture.get_current_event_state()
        if self.on_click is not None:
            self.on_click(self.item_id, state, int(n_press))

    def _on_right_pressed(self, _g: Gtk.GestureClick, _n: int, x: float, y: float) -> None:
        if self.on_context_menu is not None:
            self.on_context_menu(self.item_id, self, x, y)

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 8.0 or h < 8.0:
            return
        p = V15LibTokens.palette(self._is_dark)
        r = V15LibTokens.History.ROW_CORNER_RADIUS
        rect = Graphene.Rect().init(0.0, 0.0, w, h)
        rr = make_rounded_rect(0.0, 0.0, w, h, r)

        if self._is_selected:
            snapshot.push_rounded_clip(rr)
            p0, p1 = css_gradient_points(V15LibTokens.History.ROW_SELECTED_GRAD_DEGREES, w, h)
            snapshot.append_linear_gradient(
                rect,
                p0,
                p1,
                [
                    make_gsk_stop(0.0, p.row_selected_grad_start),
                    make_gsk_stop(1.0, p.row_selected_grad_end),
                ],
            )
            snapshot.pop()
            append_rounded_border(snapshot, 0.0, 0.0, w, h, r, 1.0, p.row_selected_border)
        elif self._is_hovered:
            snapshot.push_rounded_clip(rr)
            snapshot.append_color(p.row_hover_bg.to_gdk(), rect)
            snapshot.pop()

        if self._row is not None:
            self.snapshot_child(self._row, snapshot)


# ---------------------------------------------------------------------------
# Gallery Card (.native-gallery .clip: height 170, radius 10)
# ---------------------------------------------------------------------------


class _V15LibraryGalleryCard(Gtk.Widget):
    """Gallery view card (`height: 170`, `radius: 10`, full-border accent on select)."""

    def __init__(
        self,
        item: ClipboardItem,
        *,
        is_dark: bool,
        on_click: Optional[Callable[[str, Gdk.ModifierType, int], None]] = None,
        on_context_menu: Optional[Callable[[str, Gtk.Widget, float, float], None]] = None,
    ) -> None:
        super().__init__()
        self.set_size_request(
            int(V15LibTokens.History.GALLERY_MIN_CARD_WIDTH),
            int(V15LibTokens.History.GALLERY_CARD_HEIGHT),
        )
        self.set_hexpand(True)
        self.set_vexpand(False)
        self.set_overflow(Gtk.Overflow.HIDDEN)

        self.item = item
        self.item_id = item.id
        self.identity = V15ContentIdentityRegistry.shared().identity(item)
        self._is_dark = bool(is_dark)
        self._is_selected = False
        self._is_hovered = False
        self.on_click = on_click
        self.on_context_menu = on_context_menu

        outer = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=6)
        outer.set_margin_top(10)
        outer.set_margin_bottom(9)
        outer.set_margin_start(11)
        outer.set_margin_end(11)

        head = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=6)
        self._kind_glyph = V15GlyphWidget(size=15.0, identity=self.identity, is_dark=self._is_dark)
        self._kind_lbl = Gtk.Label(label=self.identity.display_name)
        self._kind_lbl.add_css_class("v15-lib-row-sub")
        self._kind_lbl.set_xalign(0.0)
        self._kind_lbl.set_hexpand(True)
        self._kind_lbl.set_ellipsize(Pango.EllipsizeMode.END)
        self._time_lbl = Gtk.Label(label=item.relative_time)
        self._time_lbl.add_css_class("v15-lib-row-time")
        head.append(self._kind_glyph)
        head.append(self._kind_lbl)
        head.append(self._time_lbl)
        outer.append(head)

        self._body_slot = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=4)
        self._body_slot.set_vexpand(True)
        self._body_slot.set_hexpand(True)
        self._body_slot.set_overflow(Gtk.Overflow.HIDDEN)
        outer.append(self._body_slot)

        foot = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=5)
        self._src_icon = _V15MiniSourceIcon()
        self._src_lbl = Gtk.Label(label="")
        self._src_lbl.add_css_class("v15-lib-row-sub")
        self._src_lbl.set_xalign(0.0)
        self._src_lbl.set_hexpand(True)
        self._src_lbl.set_ellipsize(Pango.EllipsizeMode.END)
        self._pin_glyph = V15GlyphWidget(size=11.0, action_name="pin", color=V15LibTokens.LIGHT.accent)
        foot.append(self._src_icon)
        foot.append(self._src_lbl)
        foot.append(self._pin_glyph)
        outer.append(foot)

        self._outer = outer
        self._outer.set_parent(self)

        motion = Gtk.EventControllerMotion.new()
        motion.connect("enter", lambda *_: self._set_hovered(True))
        motion.connect("leave", lambda *_: self._set_hovered(False))
        self.add_controller(motion)

        click = Gtk.GestureClick.new()
        click.set_button(1)
        click.connect("pressed", self._on_left_pressed)
        self.add_controller(click)

        rclick = Gtk.GestureClick.new()
        rclick.set_button(3)
        rclick.connect("pressed", self._on_right_pressed)
        self.add_controller(rclick)

        self.bind(item, is_dark=self._is_dark)

    def do_dispose(self) -> None:
        if self._outer is not None:
            self._outer.unparent()
            self._outer = None  # type: ignore[assignment]
        Gtk.Widget.do_dispose(self)

    def do_measure(self, orientation: Gtk.Orientation, for_size: int) -> tuple[int, int, int, int]:
        h = V15LibTokens.History
        if orientation == Gtk.Orientation.HORIZONTAL:
            return (int(h.GALLERY_MIN_CARD_WIDTH), int(h.GALLERY_MIN_CARD_WIDTH + 32), -1, -1)
        return (int(h.GALLERY_CARD_HEIGHT), int(h.GALLERY_CARD_HEIGHT), -1, -1)

    def do_size_allocate(self, width: int, height: int, baseline: int) -> None:
        if self._outer is not None and width > 0 and height > 0:
            self._outer.measure(Gtk.Orientation.HORIZONTAL, height)
            self._outer.allocate(width, height, baseline, None)

    def _set_hovered(self, flag: bool) -> None:
        self._is_hovered = flag
        self.queue_draw()

    def _on_left_pressed(self, gesture: Gtk.GestureClick, n_press: int, _x: float, _y: float) -> None:
        if self.on_click is not None:
            self.on_click(self.item_id, gesture.get_current_event_state(), int(n_press))

    def _on_right_pressed(self, _g: Gtk.GestureClick, _n: int, x: float, y: float) -> None:
        if self.on_context_menu is not None:
            self.on_context_menu(self.item_id, self, x, y)

    def set_selected(self, selected: bool) -> None:
        if self._is_selected != bool(selected):
            self._is_selected = bool(selected)
            self.queue_draw()

    def bind(self, item: ClipboardItem, *, is_dark: bool) -> None:
        self.item = item
        self.item_id = item.id
        self.identity = V15ContentIdentityRegistry.shared().identity(item)
        self._is_dark = bool(is_dark)

        self._kind_glyph.set_identity(self.identity, is_dark=self._is_dark)
        self._kind_lbl.set_text(self.identity.display_name)
        self._time_lbl.set_text(item.relative_time)

        show_src = V15Motion.source_visible()
        self._src_icon.set_visible(show_src)
        self._src_lbl.set_visible(show_src)
        if show_src:
            self._src_lbl.set_text(V15SourceAttribution.display_name(item))
            gicon = V15SourceAttribution.system_icon(item)
            self._src_icon.set_paintable(
                V15SourceAttribution.resolve_icon_paintable(gicon, 16, self.get_scale_factor()) if gicon else None
            )

        p = V15LibTokens.palette(self._is_dark)
        self._pin_glyph.set_action("pin", p.accent, stroke_width=1.7)
        self._pin_glyph.set_visible(bool(item.pinned))
        self._rebuild_body()
        self.queue_draw()

    def _rebuild_body(self) -> None:
        child = self._body_slot.get_first_child()
        while child is not None:
            nxt = child.get_next_sibling()
            self._body_slot.remove(child)
            child = nxt

        ident = self.identity
        item = self.item

        if ident.family == ContentFamily.COLOR:
            sw = V15Color.parse_any(item.effective_text) or V15Color.hex("#4e79c4")
            swatch_w = _V15GallerySwatch(sw, item.effective_text.strip())
            self._body_slot.append(swatch_w)
            return

        if ident.family == ContentFamily.IMAGE or item.kind == "image":
            pic = Gtk.Picture()
            pic.set_content_fit(Gtk.ContentFit.COVER)
            pic.set_hexpand(True)
            pic.set_vexpand(True)
            cache = BoundedPreviewCache.shared()
            key = f"clip:{item.id}"
            tex = cache.image(key)
            if tex is None and item.thumbnail_data_url:
                tex = decode_data_url_texture(item.thumbnail_data_url)
                if tex is not None:
                    cache.store_image(key, tex)
            if tex is not None:
                pic.set_paintable(tex)
                self._body_slot.append(pic)
                return

        if ident.family == ContentFamily.CODE:
            lbl = Gtk.Label()
            lbl.set_xalign(0.0)
            lbl.set_yalign(0.0)
            lbl.set_wrap(True)
            lbl.set_wrap_mode(Pango.WrapMode.WORD_CHAR)
            lbl.set_lines(5)
            lbl.set_max_width_chars(24)
            lbl.set_ellipsize(Pango.EllipsizeMode.END)
            snippet = "\n".join((item.effective_text or item.preview or "").splitlines()[:6])
            lbl.set_markup(f'<span font_family="monospace" size="9500">{highlight_code_pango_markup(snippet, ident.language or "")}</span>')
            box = _V15GalleryCodeWell(lbl, self._is_dark)
            self._body_slot.append(box)
            return

        if ident.family == ContentFamily.LINK or item.kind == "link" or item.kind == "image":
            card_text = item.display_title or ident.display_name
        else:
            card_text = (item.effective_text or item.preview or item.display_title or "").strip()[:240]
        lbl = Gtk.Label(label=card_text)
        lbl.add_css_class("v15-lib-row-title" if ident.family in (ContentFamily.LINK, ContentFamily.DOCUMENT, ContentFamily.ARCHIVE, ContentFamily.FILE) else "v15-lib-inspector-body")
        lbl.set_xalign(0.0)
        lbl.set_yalign(0.0)
        lbl.set_wrap(True)
        lbl.set_wrap_mode(Pango.WrapMode.WORD_CHAR)
        lbl.set_lines(4)
        lbl.set_max_width_chars(24)
        lbl.set_ellipsize(Pango.EllipsizeMode.END)
        self._body_slot.append(lbl)

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 10.0 or h < 10.0:
            return
        p = V15LibTokens.palette(self._is_dark)
        r = V15LibTokens.History.GALLERY_CORNER_RADIUS
        rect = Graphene.Rect().init(0.0, 0.0, w, h)
        rr = make_rounded_rect(0.0, 0.0, w, h, r)

        snapshot.push_rounded_clip(rr)
        p0, p1 = css_gradient_points(145.0, w, h)
        snapshot.append_linear_gradient(
            rect,
            p0,
            p1,
            [
                make_gsk_stop(0.0, p.gallery_card_start),
                make_gsk_stop(1.0, p.gallery_card_end),
            ],
        )
        snapshot.pop()

        if self._is_selected:
            append_rounded_border(snapshot, 0.0, 0.0, w, h, r, 2.0, p.gallery_card_selected_border)
        else:
            bcol = p.accent.scaled_alpha(0.45) if self._is_hovered else p.gallery_card_border
            append_rounded_border(snapshot, 0.0, 0.0, w, h, r, 1.0, bcol)

        if self._outer is not None:
            self.snapshot_child(self._outer, snapshot)


class _V15GallerySwatch(Gtk.Widget):
    def __init__(self, color: ColorRGBA, text: str) -> None:
        super().__init__()
        self._color = color
        self._text = text
        self.set_hexpand(True)
        self.set_vexpand(True)

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 8.0 or h < 8.0:
            return
        rr = make_rounded_rect(0.0, 0.0, w, h, 8.0)
        snapshot.push_rounded_clip(rr)
        snapshot.append_color(self._color.to_gdk(), Graphene.Rect().init(0.0, 0.0, w, h))
        snapshot.pop()
        lum = 0.299 * self._color.r + 0.587 * self._color.g + 0.114 * self._color.b
        fg = ColorRGBA(0.10, 0.15, 0.24, 0.92) if lum > 0.65 else ColorRGBA(1.0, 1.0, 1.0, 0.96)
        layout = Pango.Layout.new(self.get_pango_context())
        layout.set_font_description(Pango.FontDescription.from_string("Monospace Bold 12px"))
        layout.set_text(self._text[:20], -1)
        _, log = layout.get_pixel_extents()
        snapshot.save()
        snapshot.translate(Graphene.Point().init(10.0 - float(log.x), h - 10.0 - float(log.height) - float(log.y)))
        snapshot.append_layout(layout, fg.to_gdk())
        snapshot.restore()


class _V15GalleryCodeWell(Gtk.Widget):
    def __init__(self, child: Gtk.Widget, is_dark: bool) -> None:
        super().__init__()
        self.set_layout_manager(Gtk.BinLayout())
        self.set_hexpand(True)
        self.set_vexpand(True)
        self._is_dark = is_dark
        child.set_margin_top(6)
        child.set_margin_bottom(6)
        child.set_margin_start(8)
        child.set_margin_end(8)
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
        if w < 8.0 or h < 8.0:
            return
        p = V15LibTokens.palette(self._is_dark)
        rr = make_rounded_rect(0.0, 0.0, w, h, 8.0)
        snapshot.push_rounded_clip(rr)
        snapshot.append_color(p.code_well_bg.to_gdk(), Graphene.Rect().init(0.0, 0.0, w, h))
        if self._child is not None:
            self.snapshot_child(self._child, snapshot)
        snapshot.pop()


# ---------------------------------------------------------------------------
# History Container View (Section Head + Batch Bar + List / Gallery)
# ---------------------------------------------------------------------------


class V15LibraryHistoryView(Gtk.Box):
    """Main history column hosting Section Head, inline Batch Bar, List view, and Gallery view."""

    def __init__(
        self,
        *,
        on_sort_changed: Optional[Callable[[V15LibrarySortMode], None]] = None,
        on_view_mode_changed: Optional[Callable[[V15LibraryViewMode], None]] = None,
        on_item_clicked: Optional[Callable[[str, Gdk.ModifierType, int], None]] = None,
        on_item_context_menu: Optional[Callable[[str, Gtk.Widget, float, float], None]] = None,
        on_batch_preview: Optional[Callable[[], None]] = None,
        on_batch_pin: Optional[Callable[[], None]] = None,
        on_batch_copy: Optional[Callable[[], None]] = None,
        on_batch_delete: Optional[Callable[[], None]] = None,
        on_clear_selection: Optional[Callable[[], None]] = None,
    ) -> None:
        super().__init__(orientation=Gtk.Orientation.VERTICAL, spacing=0)
        self.set_hexpand(True)
        self.set_vexpand(True)

        self._is_dark = V15Motion.is_dark_theme()
        self._view_mode = V15LibraryViewMode.LIST
        self._sort_mode = V15LibrarySortMode.NEWEST
        self._items: list[ClipboardItem] = []
        self._selected_ids: set[str] = set()

        self._row_widgets: dict[str, _V15LibraryListRow] = {}
        self._card_widgets: dict[str, _V15LibraryGalleryCard] = {}

        self.on_item_clicked = on_item_clicked
        self.on_item_context_menu = on_item_context_menu

        self.section_head = V15LibrarySectionHeadView(
            on_sort_changed=on_sort_changed,
            on_view_mode_changed=on_view_mode_changed,
        )
        self.append(self.section_head)

        self.batch_bar = V15LibraryBatchBarView(
            on_preview=on_batch_preview,
            on_toggle_pin=on_batch_pin,
            on_batch_copy=on_batch_copy,
            on_delete=on_batch_delete,
            on_clear=on_clear_selection,
        )
        self.append(self.batch_bar)

        # List ScrolledWindow
        self._list_scroll = Gtk.ScrolledWindow()
        self._list_scroll.set_policy(Gtk.PolicyType.NEVER, Gtk.PolicyType.AUTOMATIC)
        self._list_scroll.set_hexpand(True)
        self._list_scroll.set_vexpand(True)
        self._list_box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=2)
        self._list_box.set_margin_start(8)
        self._list_box.set_margin_end(8)
        self._list_box.set_margin_bottom(14)
        self._list_scroll.set_child(self._list_box)
        self.append(self._list_scroll)

        # Gallery ScrolledWindow
        self._gallery_scroll = Gtk.ScrolledWindow()
        self._gallery_scroll.set_policy(Gtk.PolicyType.NEVER, Gtk.PolicyType.AUTOMATIC)
        self._gallery_scroll.set_hexpand(True)
        self._gallery_scroll.set_vexpand(True)
        self._gallery_scroll.set_visible(False)

        self._gallery_flow = Gtk.FlowBox()
        self._gallery_flow.set_selection_mode(Gtk.SelectionMode.NONE)
        self._gallery_flow.set_homogeneous(True)
        self._gallery_flow.set_min_children_per_line(1)
        self._gallery_flow.set_max_children_per_line(8)
        self._gallery_flow.set_row_spacing(int(V15LibTokens.History.GALLERY_GAP))
        self._gallery_flow.set_column_spacing(int(V15LibTokens.History.GALLERY_GAP))
        self._gallery_flow.set_margin_start(int(V15LibTokens.History.GALLERY_PADDING_H))
        self._gallery_flow.set_margin_end(int(V15LibTokens.History.GALLERY_PADDING_H))
        self._gallery_flow.set_margin_bottom(16)
        self._gallery_flow.set_valign(Gtk.Align.START)
        self._gallery_scroll.set_child(self._gallery_flow)
        self.append(self._gallery_scroll)

        self._empty_lbl = Gtk.Label(label="暂无剪贴板记录")
        self._empty_lbl.add_css_class("v15-lib-page-sub")
        self._empty_lbl.set_halign(Gtk.Align.CENTER)
        self._empty_lbl.set_valign(Gtk.Align.CENTER)
        self._empty_lbl.set_hexpand(True)
        self._empty_lbl.set_vexpand(True)
        self._empty_lbl.set_visible(False)
        self.append(self._empty_lbl)

    @property
    def gallery_column_count(self) -> int:
        w = max(160.0, float(self._gallery_scroll.get_width()) - V15LibTokens.History.GALLERY_PADDING_H * 2.0)
        step = V15LibTokens.History.GALLERY_MIN_CARD_WIDTH + V15LibTokens.History.GALLERY_GAP
        return max(1, int((w + V15LibTokens.History.GALLERY_GAP) // step))

    def set_view_mode(self, mode: V15LibraryViewMode) -> None:
        self._view_mode = mode
        self.section_head.set_view_mode(mode)
        self._rebuild_visible_surface()

    def set_sort_mode(self, mode: V15LibrarySortMode) -> None:
        self._sort_mode = mode
        self.section_head.set_sort_mode(mode)

    def set_items(
        self,
        items: list[ClipboardItem],
        *,
        section_heading: str,
        empty_message: str = "暂无剪贴板记录",
        selected_ids: set[str],
    ) -> None:
        self._items = list(items)
        self._selected_ids = set(selected_ids)
        self.section_head.configure(section_heading, len(self._items))
        self._empty_lbl.set_text(empty_message)
        self._rebuild_visible_surface()

    def update_selection(self, selected_ids: set[str], all_pinned: bool) -> None:
        self._selected_ids = set(selected_ids)
        self.batch_bar.configure(len(self._selected_ids), all_pinned)
        for iid, row in self._row_widgets.items():
            row.set_selected(iid in self._selected_ids)
        for iid, card in self._card_widgets.items():
            card.set_selected(iid in self._selected_ids)

    def scroll_to_item(self, item_id: str) -> None:
        target: Optional[Gtk.Widget] = None
        if self._view_mode == V15LibraryViewMode.LIST:
            target = self._row_widgets.get(item_id)
            scroll = self._list_scroll
            container = self._list_box
        else:
            target = self._card_widgets.get(item_id)
            scroll = self._gallery_scroll
            container = self._gallery_flow
        if target is None or not target.get_mapped():
            return
        ok, pt = target.compute_point(container, Graphene.Point().init(0.0, 0.0))
        if not ok:
            return
        vadj = scroll.get_vadjustment()
        top = float(pt.y)
        bottom = top + float(target.get_height())
        cur = float(vadj.get_value())
        page = float(vadj.get_page_size())
        if top < cur + 12.0:
            vadj.set_value(max(0.0, top - 12.0))
        elif bottom > cur + page - 12.0:
            vadj.set_value(max(0.0, bottom - page + 12.0))

    def apply_theme(self, is_dark: bool) -> None:
        self._is_dark = bool(is_dark)
        self.section_head.apply_theme(self._is_dark)
        self.batch_bar.apply_theme(self._is_dark)
        for row in self._row_widgets.values():
            row.apply_theme(self._is_dark)
        for card in self._card_widgets.values():
            card.bind(card.item, is_dark=self._is_dark)

    def _clear_box(self, box: Gtk.Box) -> None:
        c = box.get_first_child()
        while c is not None:
            nxt = c.get_next_sibling()
            box.remove(c)
            c = nxt

    def _clear_flow(self, flow: Gtk.FlowBox) -> None:
        c = flow.get_first_child()
        while c is not None:
            nxt = c.get_next_sibling()
            flow.remove(c)
            c = nxt

    def _rebuild_visible_surface(self) -> None:
        is_empty = len(self._items) == 0
        self._empty_lbl.set_visible(is_empty)
        self._list_scroll.set_visible((not is_empty) and self._view_mode == V15LibraryViewMode.LIST)
        self._gallery_scroll.set_visible((not is_empty) and self._view_mode == V15LibraryViewMode.GALLERY)

        self._row_widgets.clear()
        self._card_widgets.clear()
        self._clear_box(self._list_box)
        self._clear_flow(self._gallery_flow)

        if is_empty:
            return

        if self._view_mode == V15LibraryViewMode.LIST:
            now = dt.datetime.now()
            use_groups = self._sort_mode != V15LibrarySortMode.TITLE_ASC
            last_group: Optional[str] = None
            for item in self._items:
                if use_groups:
                    grp = _time_group_label(item, now)
                    if grp != last_group:
                        last_group = grp
                        hdr = Gtk.Label(label=grp)
                        hdr.add_css_class("v15-lib-group-label")
                        hdr.set_xalign(0.0)
                        hdr.set_margin_top(10 if self._list_box.get_first_child() is not None else 4)
                        hdr.set_margin_bottom(4)
                        hdr.set_margin_start(10)
                        self._list_box.append(hdr)
                row = _V15LibraryListRow(
                    item,
                    is_dark=self._is_dark,
                    on_click=self.on_item_clicked,
                    on_context_menu=self.on_item_context_menu,
                )
                row.set_selected(item.id in self._selected_ids)
                self._row_widgets[item.id] = row
                self._list_box.append(row)
        else:
            for item in self._items:
                card = _V15LibraryGalleryCard(
                    item,
                    is_dark=self._is_dark,
                    on_click=self.on_item_clicked,
                    on_context_menu=self.on_item_context_menu,
                )
                card.set_selected(item.id in self._selected_ids)
                self._card_widgets[item.id] = card
                self._gallery_flow.append(card)
