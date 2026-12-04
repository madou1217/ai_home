"""V15 Native Library Advanced Settings view (grouped 60px rows, in-place animated switches).

Implements `docs/architecture/lumen-v15-exact-tokens.md`, `paste-lumen-v15.html`, and `README-Lumen-V15.md`:
- Centered scrollable column (`max-width: 720px`) with grouped rounded (`10px`, `1px var(--a-line)`)
  sections and `min-height: 60px` rows.
- Strictly ZERO large full-card Alert/notice containers and ZERO left colored accent bars (`AGENTS.md`).
- In-place `V15LibToggleSwitch` controls that smoothly slide without rebuilding the view on state updates.
"""

from __future__ import annotations

from typing import Callable, Optional

from gi.repository import Graphene, Pango

from .. import __version__
from ..releases import release_check
from ..api import ClipboardStore
from ..capabilities import Gtk
from .library_tokens import V15LibTokens, V15LibToggleSwitch, V15LibraryPrefs
from .materials import append_rounded_border, make_rounded_rect
from .tokens import V15Motion


class _V15SettingsGroupCard(Gtk.Widget):
    """Rounded settings group container (`radius: 10`, `1px var(--a-line)` border, zero left bar)."""

    def __init__(self) -> None:
        super().__init__()
        self.set_layout_manager(Gtk.BinLayout())
        self.set_hexpand(True)
        self.set_vexpand(False)
        self._is_dark = V15Motion.is_dark_theme()
        self._box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=0)
        self._box.set_parent(self)

    def do_dispose(self) -> None:
        if self._box is not None:
            self._box.unparent()
            self._box = None  # type: ignore[assignment]
        Gtk.Widget.do_dispose(self)

    def add_row(self, widget: Gtk.Widget) -> None:
        if self._box.get_first_child() is not None:
            sep = Gtk.Separator(orientation=Gtk.Orientation.HORIZONTAL)
            sep.set_margin_start(16)
            sep.set_margin_end(16)
            self._box.append(sep)
        self._box.append(widget)

    def apply_theme(self, is_dark: bool) -> None:
        self._is_dark = bool(is_dark)
        self.queue_draw()

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 10.0 or h < 10.0:
            return
        p = V15LibTokens.palette(self._is_dark)
        rr = make_rounded_rect(0.0, 0.0, w, h, 10.0)
        snapshot.push_rounded_clip(rr)
        snapshot.append_color(p.panel.to_gdk(), Graphene.Rect().init(0.0, 0.0, w, h))
        if self._box is not None:
            self.snapshot_child(self._box, snapshot)
        snapshot.pop()
        append_rounded_border(snapshot, 0.0, 0.0, w, h, 10.0, 1.0, p.line)


def _make_settings_row(
    title: str,
    subtitle: str,
    control: Gtk.Widget,
) -> tuple[Gtk.Box, Gtk.Label]:
    row = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=14)
    row.set_size_request(-1, 60)
    row.set_margin_start(16)
    row.set_margin_end(16)
    row.set_margin_top(10)
    row.set_margin_bottom(10)
    row.set_valign(Gtk.Align.CENTER)

    text_col = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=3)
    text_col.set_hexpand(True)
    text_col.set_valign(Gtk.Align.CENTER)

    t_lbl = Gtk.Label(label=title)
    t_lbl.add_css_class("v15-lib-row-title")
    t_lbl.set_xalign(0.0)

    s_lbl = Gtk.Label(label=subtitle)
    s_lbl.add_css_class("v15-lib-row-sub")
    s_lbl.set_xalign(0.0)
    s_lbl.set_wrap(True)
    s_lbl.set_wrap_mode(Pango.WrapMode.WORD_CHAR)

    text_col.append(t_lbl)
    text_col.append(s_lbl)

    control.set_valign(Gtk.Align.CENTER)
    row.append(text_col)
    row.append(control)
    return row, s_lbl


class V15LibrarySettingsView(Gtk.ScrolledWindow):
    """Centered V15 Settings surface mounted in the workspace column when '高级设置' is active."""

    _RETENTION_VALUES: tuple[int, ...] = (7, 30, 90, 365)
    _RETENTION_LABELS: tuple[str, ...] = ("7 天", "30 天", "90 天", "365 天")
    _MAX_ITEMS_VALUES: tuple[int, ...] = (100, 500, 1000, 5000)
    _MAX_ITEMS_LABELS: tuple[str, ...] = ("100 条", "500 条", "1000 条", "5000 条")
    _ORBIT_POS_VALUES: tuple[str, ...] = ("bottom", "left", "right")
    _ORBIT_POS_LABELS: tuple[str, ...] = ("屏幕底部", "屏幕左侧", "屏幕右侧")

    def __init__(
        self,
        *,
        on_toast: Optional[Callable[[str], None]] = None,
        on_clear_history: Optional[Callable[[], None]] = None,
    ) -> None:
        super().__init__()
        self.set_policy(Gtk.PolicyType.NEVER, Gtk.PolicyType.AUTOMATIC)
        self.set_hexpand(True)
        self.set_vexpand(True)
        self.set_propagate_natural_width(False)

        self._store = ClipboardStore.shared()
        self._is_dark = V15Motion.is_dark_theme()
        self._suppress_signals = False
        self.on_toast = on_toast
        self.on_clear_history = on_clear_history
        self.bind_shortcut: Optional[Callable[[str], str]] = None

        self._group_cards: list[_V15SettingsGroupCard] = []
        self._switches: list[V15LibToggleSwitch] = []

        # Centered container capped at 720px max width while adapting cleanly down to min window width
        outer = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL)
        outer.set_hexpand(True)
        outer.set_halign(Gtk.Align.CENTER)
        outer.set_margin_start(24)
        outer.set_margin_end(24)
        outer.set_margin_top(6)
        outer.set_margin_bottom(32)

        col = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=0)
        col.set_size_request(680, -1)
        col.set_hexpand(False)
        outer.append(col)

        # --- Group 1: 外观与动效 ---
        col.append(self._make_section_label("外观与动效", first=True))
        g_appear = _V15SettingsGroupCard()
        self._group_cards.append(g_appear)

        self._theme_dd = Gtk.DropDown.new_from_strings(["浅色", "深色"])
        self._theme_dd.add_css_class("v15-lib-settings-dd")
        self._theme_dd.connect("notify::selected", self._on_theme_changed)
        row_theme, _ = _make_settings_row("界面主题", "切换应用与 Orbit 轨道的明暗外观。", self._theme_dd)
        g_appear.add_row(row_theme)

        self._motion_sw = V15LibToggleSwitch(label="动态效果", on_toggle=self._on_motion_toggled)
        self._switches.append(self._motion_sw)
        row_motion, _ = _make_settings_row("动态效果", "启用面板折叠、柔光解构与过渡缓动。", self._motion_sw)
        g_appear.add_row(row_motion)

        self._glow_sw = V15LibToggleSwitch(label="光学高光与材质", on_toggle=self._on_glow_toggled)
        self._switches.append(self._glow_sw)
        row_glow, _ = _make_settings_row("光学高光与材质", "在 Orbit 轨道与卡片表面呈现指针跟随流光。", self._glow_sw)
        g_appear.add_row(row_glow)

        self._particles_sw = V15LibToggleSwitch(label="柔光粒子", on_toggle=self._on_particles_toggled)
        self._switches.append(self._particles_sw)
        row_part, _ = _make_settings_row("柔光粒子", "删除解构与新记录捕获时呈现星尘粒子效果。", self._particles_sw)
        g_appear.add_row(row_part)

        col.append(g_appear)

        # --- Group 2: 来源与隐私 ---
        col.append(self._make_section_label("来源与隐私"))
        g_priv = _V15SettingsGroupCard()
        self._group_cards.append(g_priv)

        self._source_sw = V15LibToggleSwitch(label="显示复制来源", on_toggle=self._on_source_toggled)
        self._switches.append(self._source_sw)
        row_src, _ = _make_settings_row("显示复制来源", "在列表、卡片与详情中展示来源应用名称及图标。", self._source_sw)
        g_priv.add_row(row_src)

        self._capture_sw = V15LibToggleSwitch(label="自动采集系统剪贴板", on_toggle=self._on_capture_toggled)
        self._switches.append(self._capture_sw)
        row_cap, self._capture_sub = _make_settings_row(
            "自动采集系统剪贴板",
            "由本机 AIH 服务监听并记录新复制的文本、图片与文件。",
            self._capture_sw,
        )
        g_priv.add_row(row_cap)

        # Excluded apps row (input + removable chips)
        excl_wrap = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=10)
        excl_wrap.set_margin_start(16)
        excl_wrap.set_margin_end(16)
        excl_wrap.set_margin_top(12)
        excl_wrap.set_margin_bottom(14)

        excl_top = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=10)
        excl_text = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=3)
        excl_text.set_hexpand(True)
        excl_t = Gtk.Label(label="隐私排除应用")
        excl_t.add_css_class("v15-lib-row-title")
        excl_t.set_xalign(0.0)
        excl_s = Gtk.Label(label="来自下列应用的敏感剪贴板内容将被本地忽略。")
        excl_s.add_css_class("v15-lib-row-sub")
        excl_s.set_xalign(0.0)
        excl_text.append(excl_t)
        excl_text.append(excl_s)

        add_box = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=6)
        add_box.set_valign(Gtk.Align.CENTER)
        self._excl_entry = Gtk.Entry()
        self._excl_entry.add_css_class("v15-lib-settings-input")
        self._excl_entry.set_placeholder_text("输入应用名称…")
        self._excl_entry.set_width_chars(16)
        self._excl_entry.connect("activate", lambda _e: self._add_excluded_app())
        add_btn = Gtk.Button(label="添加")
        add_btn.add_css_class("v15-lib-secondary-btn")
        add_btn.connect("clicked", lambda _b: self._add_excluded_app())
        add_box.append(self._excl_entry)
        add_box.append(add_btn)

        excl_top.append(excl_text)
        excl_top.append(add_box)
        excl_wrap.append(excl_top)

        self._excl_chips = Gtk.FlowBox()
        self._excl_chips.set_selection_mode(Gtk.SelectionMode.NONE)
        self._excl_chips.set_row_spacing(6)
        self._excl_chips.set_column_spacing(6)
        excl_wrap.append(self._excl_chips)
        g_priv.add_row(excl_wrap)

        col.append(g_priv)

        # --- Group 3: 快捷键与轨道 ---
        col.append(self._make_section_label("快捷键与轨道"))
        g_keys = _V15SettingsGroupCard()
        self._group_cards.append(g_keys)

        self._hotkey_dd = Gtk.DropDown.new_from_strings(list(V15LibraryPrefs.SUPPORTED_ORBIT_HOTKEYS))
        self._hotkey_dd.add_css_class("v15-lib-settings-dd")
        self._hotkey_dd.connect("notify::selected", self._on_hotkey_changed)
        row_hk, self.hotkey_status = _make_settings_row("呼出 Orbit 轨道", "全局与窗口内快速唤起底部悬浮轨道的快捷键组合。", self._hotkey_dd)
        g_keys.add_row(row_hk)
        self.capture_button = Gtk.Button(label="截屏")
        row_capture, self.capture_status = _make_settings_row("区域截屏", "Ctrl+Alt+S 拖选区域，松开复制到剪贴板。", self.capture_button)
        g_keys.add_row(row_capture)

        self._orbit_pos_dd = Gtk.DropDown.new_from_strings(list(self._ORBIT_POS_LABELS))
        self._orbit_pos_dd.add_css_class("v15-lib-settings-dd")
        self._orbit_pos_dd.connect("notify::selected", self._on_orbit_pos_changed)
        row_pos, _ = _make_settings_row("Orbit 停靠边缘", "选择轨道吸附的屏幕边缘位置（默认底部）。", self._orbit_pos_dd)
        g_keys.add_row(row_pos)

        # Compact inline shortcut keycap strip (never an Alert box)
        kbd_box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=8)
        kbd_box.set_margin_start(16)
        kbd_box.set_margin_end(16)
        kbd_box.set_margin_top(12)
        kbd_box.set_margin_bottom(12)
        kbd_t = Gtk.Label(label="管理窗口快捷键")
        kbd_t.add_css_class("v15-lib-row-title")
        kbd_t.set_xalign(0.0)
        kbd_box.append(kbd_t)

        kbd_flow = Gtk.FlowBox()
        kbd_flow.set_selection_mode(Gtk.SelectionMode.NONE)
        kbd_flow.set_row_spacing(6)
        kbd_flow.set_column_spacing(12)
        for keys_txt, desc_txt in (
            ("Ctrl+F / /", "搜索"),
            ("Ctrl+N", "新建记录"),
            ("Space", "快速预览"),
            ("Enter", "复制选中"),
            ("Ctrl+Z", "撤销移除"),
            ("Ctrl+A", "全选"),
            ("Ctrl+Alt+S", "折叠侧栏"),
            ("Ctrl+Alt+I", "折叠详情"),
            ("Ctrl+Shift+D", "切换深浅主题"),
        ):
            item_box = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=5)
            cap = Gtk.Label(label=keys_txt)
            cap.add_css_class("v15-lib-keycap")
            dl = Gtk.Label(label=desc_txt)
            dl.add_css_class("v15-lib-row-sub")
            item_box.append(cap)
            item_box.append(dl)
            kbd_flow.append(item_box)
        kbd_box.append(kbd_flow)
        g_keys.add_row(kbd_box)

        col.append(g_keys)

        # --- Group 4: 存储与同步 ---
        col.append(self._make_section_label("存储与同步"))
        g_store = _V15SettingsGroupCard()
        self._group_cards.append(g_store)

        self._retention_dd = Gtk.DropDown.new_from_strings(list(self._RETENTION_LABELS))
        self._retention_dd.add_css_class("v15-lib-settings-dd")
        self._retention_dd.connect("notify::selected", self._on_retention_changed)
        row_ret, _ = _make_settings_row("历史保留期限", "超过保留天数的未固定记录将自动清理。", self._retention_dd)
        g_store.add_row(row_ret)

        self._max_items_dd = Gtk.DropDown.new_from_strings(list(self._MAX_ITEMS_LABELS))
        self._max_items_dd.add_css_class("v15-lib-settings-dd")
        self._max_items_dd.connect("notify::selected", self._on_max_items_changed)
        row_max, _ = _make_settings_row("最大历史条数", "限制本地资料库保存的最大记录上限。", self._max_items_dd)
        g_store.add_row(row_max)

        sync_ctrl = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=10)
        sync_ctrl.set_valign(Gtk.Align.CENTER)
        self._sync_now_btn = Gtk.Button(label="立即同步")
        self._sync_now_btn.add_css_class("v15-lib-secondary-btn")
        self._sync_now_btn.connect("clicked", lambda _b: self._trigger_sync())
        self._sync_sw = V15LibToggleSwitch(label="跨设备剪贴板同步", on_toggle=self._on_sync_toggled)
        self._switches.append(self._sync_sw)
        sync_ctrl.append(self._sync_now_btn)
        sync_ctrl.append(self._sync_sw)
        row_sync, self._sync_sub = _make_settings_row(
            "跨设备剪贴板同步",
            "与已配置的远端 AIH 服务同步最新剪贴板记录。",
            sync_ctrl,
        )
        g_store.add_row(row_sync)

        self._clear_btn = Gtk.Button(label="清空历史记录…")
        self._clear_btn.add_css_class("v15-lib-danger-btn")
        self._clear_btn.connect("clicked", lambda _b: self.on_clear_history() if self.on_clear_history else None)
        row_clear, self._clear_sub = _make_settings_row(
            "清空历史记录",
            "移除所有未固定的剪贴板历史，操作不可批量回退。",
            self._clear_btn,
        )
        g_store.add_row(row_clear)

        col.append(g_store)

        col.append(self._make_section_label("关于"))
        group = _V15SettingsGroupCard()
        self._group_cards.append(group)
        check = Gtk.Button(label="检查更新")
        check.add_css_class("v15-lib-secondary-btn")
        row, status = _make_settings_row("Lumen", f"版本 {__version__}", check)
        def finished(message, latest):
            status.set_text(f"版本 {__version__} · {message}")
            check.set_label("前往 GitHub 下载" if latest else "检查更新")
            check.set_sensitive(True)
        def clicked(_button):
            if release_check.latest:
                release_check.open_latest()
            elif not release_check.busy:
                check.set_sensitive(False)
                status.set_text(f"版本 {__version__} · 正在检查…")
                release_check.check(finished)
        check.connect("clicked", clicked)
        group.add_row(row)
        col.append(group)
        self.set_child(outer)
        self._rebuild_excluded_chips()
        self.sync_from_store(animated=False)

    @staticmethod
    def _make_section_label(text: str, first: bool = False) -> Gtk.Label:
        lbl = Gtk.Label(label=text)
        lbl.add_css_class("v15-lib-group-label")
        lbl.set_xalign(0.0)
        lbl.set_margin_start(4)
        lbl.set_margin_top(4 if first else 20)
        lbl.set_margin_bottom(8)
        return lbl

    def apply_theme(self, is_dark: bool) -> None:
        self._is_dark = bool(is_dark)
        for card in self._group_cards:
            card.apply_theme(self._is_dark)
        for sw in self._switches:
            sw.apply_theme(self._is_dark)

    def sync_from_store(self, animated: bool = True) -> None:
        self._suppress_signals = True
        try:
            prefs = self._store.preferences
            st = self._store.settings
            status = self._store.status

            self._theme_dd.set_selected(1 if prefs.theme == "dark" else 0)
            self._motion_sw.set_on(bool(prefs.motion), animated=animated)
            self._glow_sw.set_on(bool(prefs.glow), animated=animated)
            self._particles_sw.set_on(bool(prefs.particles), animated=animated)
            self._source_sw.set_on(bool(getattr(prefs, "source_visible", True)), animated=animated)
            self._capture_sw.set_on(bool(st.capture_enabled), animated=animated)
            self._sync_sw.set_on(bool(st.sync_enabled), animated=animated)
            self._sync_now_btn.set_sensitive(bool(self._store.is_configured))

            hk = V15LibraryPrefs.orbit_hotkey()
            if hk in V15LibraryPrefs.SUPPORTED_ORBIT_HOTKEYS:
                self._hotkey_dd.set_selected(V15LibraryPrefs.SUPPORTED_ORBIT_HOTKEYS.index(hk))

            pos = st.quick_orbit_position if st.quick_orbit_position in self._ORBIT_POS_VALUES else "bottom"
            self._orbit_pos_dd.set_selected(self._ORBIT_POS_VALUES.index(pos))

            ret_idx = self._nearest_index(self._RETENTION_VALUES, st.retention_days, default=1)
            self._retention_dd.set_selected(ret_idx)
            max_idx = self._nearest_index(self._MAX_ITEMS_VALUES, st.max_items, default=1)
            self._max_items_dd.set_selected(max_idx)

            if status is not None:
                cap_state = "监听运行中" if status.capture.running else ("已开启" if st.capture_enabled else "已暂停")
                self._capture_sub.set_text(
                    f"由本机 AIH 服务监听新复制内容 · 当前状态：{cap_state}（共 {status.item_count} 条，固定 {status.pinned_count} 条）"
                )
                if status.sync.last_error:
                    self._sync_sub.set_text(f"最近同步提示：{status.sync.last_error}")
                else:
                    self._sync_sub.set_text("与已配置的远端 AIH 服务同步最新剪贴板记录。")
            else:
                self._capture_sub.set_text("由本机 AIH 服务监听并记录新复制的文本、图片与文件。")

            unpinned_count = sum(1 for it in self._store.items if not it.pinned)
            self._clear_sub.set_text(f"当前可清理 {unpinned_count} 条未固定记录（已固定记录将被保留）。")
            self._clear_btn.set_sensitive(unpinned_count > 0)
        finally:
            self._suppress_signals = False

    @staticmethod
    def _nearest_index(values: tuple[int, ...], current: int, default: int = 0) -> int:
        if current in values:
            return values.index(current)
        if current <= 0:
            return default
        best_i = default
        best_diff = abs(values[default] - current)
        for i, v in enumerate(values):
            d = abs(v - current)
            if d < best_diff:
                best_diff = d
                best_i = i
        return best_i

    def _rebuild_excluded_chips(self) -> None:
        c = self._excl_chips.get_first_child()
        while c is not None:
            nxt = c.get_next_sibling()
            self._excl_chips.remove(c)
            c = nxt

        apps = V15LibraryPrefs.excluded_apps()
        if not apps:
            lbl = Gtk.Label(label="未配置排除应用")
            lbl.add_css_class("v15-lib-muted")
            self._excl_chips.append(lbl)
            return

        for app_name in apps:
            pill = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=4)
            pill.add_css_class("v15-lib-chip")
            lbl = Gtk.Label(label=app_name)
            rm = Gtk.Button(label="×")
            rm.add_css_class("v15-lib-chip-btn")
            rm.set_tooltip_text(f"移除 {app_name}")
            rm.connect("clicked", lambda _b, name=app_name: self._remove_excluded_app(name))
            pill.append(lbl)
            pill.append(rm)
            self._excl_chips.append(pill)

    def _add_excluded_app(self) -> None:
        name = self._excl_entry.get_text().strip()
        if not name:
            return
        apps = V15LibraryPrefs.excluded_apps()
        apps.append(name)
        V15LibraryPrefs.set_excluded_apps(apps)
        self._excl_entry.set_text("")
        self._rebuild_excluded_chips()
        if self.on_toast:
            self.on_toast(f"已添加排除应用：{name}")

    def _remove_excluded_app(self, name: str) -> None:
        apps = [a for a in V15LibraryPrefs.excluded_apps() if a.lower() != name.lower()]
        V15LibraryPrefs.set_excluded_apps(apps)
        self._rebuild_excluded_chips()

    # --- Control Handlers ---

    def _on_theme_changed(self, *_args: object) -> None:
        if self._suppress_signals:
            return
        target = "dark" if int(self._theme_dd.get_selected()) == 1 else "light"
        self._store.update_preferences(lambda p: setattr(p, "theme", target))

    def _on_motion_toggled(self, val: bool) -> None:
        if not self._suppress_signals:
            self._store.update_preferences(lambda p: setattr(p, "motion", bool(val)))

    def _on_glow_toggled(self, val: bool) -> None:
        if not self._suppress_signals:
            self._store.update_preferences(lambda p: setattr(p, "glow", bool(val)))

    def _on_particles_toggled(self, val: bool) -> None:
        if not self._suppress_signals:
            self._store.update_preferences(lambda p: setattr(p, "particles", bool(val)))

    def _on_source_toggled(self, val: bool) -> None:
        if not self._suppress_signals:
            self._store.update_preferences(lambda p: setattr(p, "source_visible", bool(val)))

    def _on_capture_toggled(self, val: bool) -> None:
        if not self._suppress_signals:
            self._store.patch_settings(
                {"captureEnabled": bool(val)},
                on_error=lambda exc: self.on_toast(f"更新采集设置失败：{exc}") if self.on_toast else None,
            )

    def _on_hotkey_changed(self, *_args: object) -> None:
        if self._suppress_signals:
            return
        idx = int(self._hotkey_dd.get_selected())
        if 0 <= idx < len(V15LibraryPrefs.SUPPORTED_ORBIT_HOTKEYS):
            val = V15LibraryPrefs.SUPPORTED_ORBIT_HOTKEYS[idx]
            error = self.bind_shortcut(val) if self.bind_shortcut else "快捷键服务不可用"
            if error:
                self._suppress_signals = True
                try:
                    self._hotkey_dd.set_selected(V15LibraryPrefs.SUPPORTED_ORBIT_HOTKEYS.index(V15LibraryPrefs.orbit_hotkey()))
                finally:
                    self._suppress_signals = False
                self.hotkey_status.set_text(error)
                return
            V15LibraryPrefs.set_orbit_hotkey(val)
            self.hotkey_status.set_text(f"已启用 {val}")
            if self.on_toast:
                self.on_toast(f"Orbit 呼出快捷键已设为 {val}")

    def _on_orbit_pos_changed(self, *_args: object) -> None:
        if self._suppress_signals:
            return
        idx = int(self._orbit_pos_dd.get_selected())
        if 0 <= idx < len(self._ORBIT_POS_VALUES):
            pos = self._ORBIT_POS_VALUES[idx]
            self._store.patch_settings({"quickOrbitPosition": pos})

    def _on_retention_changed(self, *_args: object) -> None:
        if self._suppress_signals:
            return
        idx = int(self._retention_dd.get_selected())
        if 0 <= idx < len(self._RETENTION_VALUES):
            self._store.patch_settings({"retentionDays": self._RETENTION_VALUES[idx]})

    def _on_max_items_changed(self, *_args: object) -> None:
        if self._suppress_signals:
            return
        idx = int(self._max_items_dd.get_selected())
        if 0 <= idx < len(self._MAX_ITEMS_VALUES):
            self._store.patch_settings({"maxItems": self._MAX_ITEMS_VALUES[idx]})

    def _on_sync_toggled(self, val: bool) -> None:
        if not self._suppress_signals:
            self._store.patch_settings({"syncEnabled": bool(val)})

    def _trigger_sync(self) -> None:
        if not self._store.is_configured:
            if self.on_toast:
                self.on_toast("未连接到本机 AIH 服务")
            return
        self._sync_now_btn.set_sensitive(False)

        def _ok(_: None) -> None:
            self._sync_now_btn.set_sensitive(True)
            self._store.refresh_items()
            self._store.refresh_status()
            if self.on_toast:
                self.on_toast("已触发剪贴板同步")

        def _err(exc: Exception) -> None:
            self._sync_now_btn.set_sensitive(True)
            if self.on_toast:
                self.on_toast(f"同步失败：{exc}")

        self._store.api.trigger_sync(on_success=_ok, on_error=_err)
