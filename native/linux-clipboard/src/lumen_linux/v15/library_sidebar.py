"""V15 Native Library left navigation sidebar (`width: 192`, brand area, 39px nav buttons, settings entry).

Implements `docs/architecture/lumen-v15-exact-tokens.md`, `paste-lumen-v15.html`, and `README-Lumen-V15.md`:
- Width `192px`, padding `23 15 15 17`, gradient `155deg #ecf1fa -> #f6f8fc 70%` (dark `145deg #18263a -> #121b2a`).
- Brand header: `29×29` radius `13` mark (`145deg #bce9ff -> #8199fa 55% -> #b9a0fd`, shadow `0 4px 16px #84b5ff50`)
  + `"Lumen"` (`15px / 660`), tagline hidden.
- Nav buttons: `height: 39`, `radius: 9`, `font-size: 12`, `gap: 10`, `padding: 0 10`, `icon: 17`;
  light selected `#dfe7fa` / `#3f65c5` + `inset 0 1px 0 #fff9`; dark `#263e64` / `#c0d2ff`.
  Strictly ZERO left vertical colored accent bars (`AGENTS.md`).
- Bottom pinned: ONLY `"高级设置"` (strictly NO `"本地资料库"` block and NO global footer).
- Fixed `192px` inner host clipped by outer width for smooth `380ms` continuous collapse without text squashing.
"""

from __future__ import annotations

from typing import Callable, Optional

from gi.repository import Graphene, Gsk, Pango

from ..capabilities import Gdk, Gtk
from .glyphs import V15Glyphs
from .identity import FILTERABLE_LOGICAL_CATEGORIES, LogicalCategory, V15ContentIdentityRegistry
from .library_tokens import V15LibGlyphs, V15LibTokens, V15LibraryNavSection
from .materials import append_rounded_border, append_rounded_shadow, css_gradient_points, make_rounded_rect
from .tokens import ColorRGBA, V15Color, V15Motion, make_gsk_stop


class _V15SidebarBrandWidget(Gtk.Widget):
    """Top sidebar brand header: `29×29` luminous mark + `"Lumen"`, tagline strictly hidden."""

    def __init__(self) -> None:
        super().__init__()
        sb = V15LibTokens.Sidebar
        total_h = int(sb.BRAND_MARK_SIZE + sb.BRAND_PADDING_BOTTOM)
        self.set_size_request(-1, total_h)
        self.set_hexpand(True)
        self.set_vexpand(False)
        self.set_overflow(Gtk.Overflow.VISIBLE)
        self.set_can_target(False)
        self._is_dark = V15Motion.is_dark_theme()

    def apply_theme(self, is_dark: bool) -> None:
        self._is_dark = bool(is_dark)
        self.queue_draw()

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = float(self.get_width())
        if w < 20.0:
            return
        sb = V15LibTokens.Sidebar
        p = V15LibTokens.palette(self._is_dark)

        pad_h = sb.BRAND_PADDING_H
        ms = sb.BRAND_MARK_SIZE
        mr = sb.BRAND_MARK_CORNER_RADIUS
        gs = sb.BRAND_MARK_GLYPH_SIZE

        # 29x29 gradient mark + soft blue glow shadow
        append_rounded_shadow(snapshot, pad_h, 0.0, ms, ms, mr, sb.BRAND_MARK_SHADOW)
        rr = make_rounded_rect(pad_h, 0.0, ms, ms, mr)
        rect = Graphene.Rect().init(pad_h, 0.0, ms, ms)
        snapshot.push_rounded_clip(rr)
        p0, p1 = css_gradient_points(sb.BRAND_MARK_GRAD_DEGREES, ms, ms)
        p0 = Graphene.Point().init(pad_h + p0.x, p0.y)
        p1 = Graphene.Point().init(pad_h + p1.x, p1.y)
        stops = [make_gsk_stop(loc, col) for loc, col in sb.BRAND_MARK_GRAD_STOPS]
        snapshot.append_linear_gradient(rect, p0, p1, stops)
        snapshot.pop()

        # White logo vector glyph centered inside mark
        snapshot.save()
        snapshot.translate(Graphene.Point().init(pad_h + (ms - gs) * 0.5, (ms - gs) * 0.5))
        V15Glyphs.append_action(snapshot, "logo", size=gs, color=ColorRGBA(1.0, 1.0, 1.0, 1.0), stroke_width=1.85)
        snapshot.restore()

        # "Lumen" 15px semibold (tagline intentionally hidden per V15 final spec)
        layout = Pango.Layout.new(self.get_pango_context())
        desc = Pango.FontDescription.from_string(f"Sans Semi-Bold {sb.BRAND_TITLE_FONT_SIZE:.1f}px")
        layout.set_font_description(desc)
        attrs = Pango.AttrList.new()
        attrs.insert(Pango.attr_letter_spacing_new(int(-0.675 * Pango.SCALE)))
        layout.set_attributes(attrs)
        layout.set_text("Lumen", -1)
        _, logical = layout.get_pixel_extents()

        tx = pad_h + ms + sb.BRAND_GAP - float(logical.x)
        ty = (ms - float(logical.height)) * 0.5 - float(logical.y)
        snapshot.save()
        snapshot.translate(Graphene.Point().init(tx, ty))
        snapshot.append_layout(layout, p.ink.to_gdk())
        snapshot.restore()


class _V15SidebarNavButton(Gtk.Widget):
    """Single sidebar navigation row (`height: 39`, `radius: 9`, `font-size: 12`, zero left bar)."""

    def __init__(
        self,
        section: V15LibraryNavSection,
        title: str,
        *,
        glyph_name: Optional[str] = None,
        category: Optional[LogicalCategory] = None,
        on_select: Optional[Callable[[V15LibraryNavSection], None]] = None,
    ) -> None:
        super().__init__()
        self.section = section
        self._title = title
        self._glyph_name = glyph_name
        self._category = category
        self.on_select = on_select

        self._is_dark = V15Motion.is_dark_theme()
        self._is_selected = False
        self._is_hovered = False
        self._is_pressed = False
        self._count: Optional[int] = None

        self.set_size_request(-1, int(V15LibTokens.Sidebar.BUTTON_HEIGHT))
        self.set_hexpand(True)
        self.set_vexpand(False)
        self.set_focusable(True)
        self.set_accessible_role(Gtk.AccessibleRole.BUTTON)
        self.update_property([Gtk.AccessibleProperty.LABEL], [title])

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

    def set_selected(self, selected: bool) -> None:
        if self._is_selected != bool(selected):
            self._is_selected = bool(selected)
            self.queue_draw()

    def set_count(self, count: Optional[int]) -> None:
        if self._count != count:
            self._count = count
            lbl = f"{self._title}，{count} 条" if count is not None else self._title
            self.update_property([Gtk.AccessibleProperty.LABEL], [lbl])
            self.queue_draw()

    def apply_theme(self, is_dark: bool) -> None:
        self._is_dark = bool(is_dark)
        self.queue_draw()

    def _on_enter(self, *_args: object) -> None:
        self._is_hovered = True
        self.queue_draw()

    def _on_leave(self, *_args: object) -> None:
        self._is_hovered = False
        self._is_pressed = False
        self.queue_draw()

    def _on_pressed(self, *_args: object) -> None:
        self._is_pressed = True
        self.queue_draw()

    def _on_released(self, _g: Gtk.GestureClick, _n: int, x: float, y: float) -> None:
        was = self._is_pressed
        self._is_pressed = False
        self.queue_draw()
        if was and -4 <= x <= self.get_width() + 4 and -4 <= y <= self.get_height() + 4:
            if self.on_select is not None:
                self.on_select(self.section)

    def _on_stopped(self, *_args: object) -> None:
        if self._is_pressed:
            self._is_pressed = False
            self.queue_draw()

    def _on_key(self, _ctrl: Gtk.EventControllerKey, keyval: int, _kc: int, _state: Gdk.ModifierType) -> bool:
        if keyval in (Gdk.KEY_Return, Gdk.KEY_KP_Enter, Gdk.KEY_space):
            if self.on_select is not None:
                self.on_select(self.section)
            return True
        return False

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 12.0 or h < 12.0:
            return

        sb = V15LibTokens.Sidebar
        p = V15LibTokens.palette(self._is_dark)

        if self._is_selected:
            bg: Optional[ColorRGBA] = p.nav_selected_bg
            fg = p.nav_selected_text
            count_fg = p.nav_selected_text.scaled_alpha(0.85)
        elif self._is_hovered:
            bg = p.nav_hover_bg
            fg = p.ink
            count_fg = p.nav_count_text
        else:
            bg = None
            fg = p.nav_text
            count_fg = p.nav_count_text

        snapshot.save()
        if self._is_pressed:
            cx, cy = w * 0.5, h * 0.5
            snapshot.translate(Graphene.Point().init(cx, cy))
            snapshot.scale(0.98, 0.98)
            snapshot.translate(Graphene.Point().init(-cx, -cy))

        if bg is not None and bg.a > 0.004:
            rr = make_rounded_rect(0.0, 0.0, w, h, sb.BUTTON_CORNER_RADIUS)
            snapshot.push_rounded_clip(rr)
            snapshot.append_color(bg.to_gdk(), Graphene.Rect().init(0.0, 0.0, w, h))
            if self._is_selected and p.nav_selected_top_highlight is not None:
                snapshot.append_color(p.nav_selected_top_highlight.to_gdk(), Graphene.Rect().init(0.0, 0.0, w, 1.0))
            snapshot.pop()

        if self.has_visible_focus():
            append_rounded_border(snapshot, 0.5, 0.5, w - 1.0, h - 1.0, sb.BUTTON_CORNER_RADIUS, 2.0, V15Color.hex("#6c9eff"))

        # Icon (17×17)
        pad_h = sb.BUTTON_PADDING_H
        icon_s = sb.BUTTON_ICON_SIZE
        ix = pad_h
        iy = (h - icon_s) * 0.5
        snapshot.save()
        snapshot.translate(Graphene.Point().init(ix, iy))
        if self._category is not None:
            ident = V15ContentIdentityRegistry.shared().identity_for_category(self._category)
            V15Glyphs.append_identity(
                snapshot,
                ident,
                size=icon_s,
                is_dark=self._is_dark,
                pango_ctx=self.get_pango_context(),
                override_color=fg if self._is_selected else None,
            )
        elif self._glyph_name is not None:
            V15LibGlyphs.append(
                snapshot,
                self._glyph_name,
                size=icon_s,
                color=fg if self._is_selected else p.nav_text,
                stroke_width=1.65,
                filled=(self._glyph_name == "pin" and self._is_selected),
            )
        snapshot.restore()

        # Right count (tabular-nums 11px)
        count_w = 0.0
        if self._count is not None:
            cl = Pango.Layout.new(self.get_pango_context())
            cdesc = Pango.FontDescription.from_string(f"Sans {sb.COUNT_FONT_SIZE:.1f}px")
            cl.set_font_description(cdesc)
            cl.set_text(str(self._count), -1)
            _, clog = cl.get_pixel_extents()
            count_w = float(clog.width) + 6.0
            cx = w - pad_h - float(clog.width) - float(clog.x)
            cy = (h - float(clog.height)) * 0.5 - float(clog.y)
            snapshot.save()
            snapshot.translate(Graphene.Point().init(cx, cy))
            snapshot.append_layout(cl, count_fg.to_gdk())
            snapshot.restore()

        # Title label (12px, SemiBold when selected, Regular otherwise)
        tl = Pango.Layout.new(self.get_pango_context())
        weight_tok = "Semi-Bold" if self._is_selected else "Normal"
        tdesc = Pango.FontDescription.from_string(f"Sans {weight_tok} {sb.BUTTON_FONT_SIZE:.1f}px")
        tl.set_font_description(tdesc)
        tl.set_ellipsize(Pango.EllipsizeMode.END)
        tx_start = ix + icon_s + sb.BUTTON_GAP
        avail_w = max(24.0, w - tx_start - pad_h - count_w)
        tl.set_width(int(avail_w * Pango.SCALE))
        tl.set_text(self._title, -1)
        _, tlog = tl.get_pixel_extents()
        tx = tx_start - float(tlog.x)
        ty = (h - float(tlog.height)) * 0.5 - float(tlog.y)
        snapshot.save()
        snapshot.translate(Graphene.Point().init(tx, ty))
        snapshot.append_layout(tl, fg.to_gdk())
        snapshot.restore()

        snapshot.restore()


class V15LibrarySidebarView(Gtk.Widget):
    """Left 192px navigation sidebar with fixed-width inner host for smooth 380ms collapse."""

    def __init__(self, on_select: Optional[Callable[[V15LibraryNavSection], None]] = None) -> None:
        super().__init__()
        self.set_vexpand(True)
        self.set_hexpand(False)
        self.set_overflow(Gtk.Overflow.HIDDEN)
        self.set_accessible_role(Gtk.AccessibleRole.NAVIGATION)
        self.update_property([Gtk.AccessibleProperty.LABEL], ["资料库导航"])

        self.on_select = on_select
        self._is_dark = V15Motion.is_dark_theme()
        self._active_section = V15LibraryNavSection.all_items()
        self._collapse_progress = 1.0
        self._buttons: dict[V15LibraryNavSection, _V15SidebarNavButton] = {}

        sb = V15LibTokens.Sidebar

        # Fixed-width 192px inner host prevents text wrap/squash while outer width animates 192 <-> 0
        self._inner = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=0)
        self._inner.set_margin_top(int(sb.PADDING_TOP))
        self._inner.set_margin_bottom(int(sb.PADDING_BOTTOM))
        self._inner.set_margin_start(int(sb.PADDING_LEFT))
        self._inner.set_margin_end(int(sb.PADDING_RIGHT))
        self._inner.set_parent(self)

        # Top brand area (29px mark + Lumen; tagline hidden)
        self._brand = _V15SidebarBrandWidget()
        self._inner.append(self._brand)

        # Scrollable nav sections
        scroll = Gtk.ScrolledWindow()
        scroll.set_policy(Gtk.PolicyType.NEVER, Gtk.PolicyType.AUTOMATIC)
        scroll.set_vexpand(True)
        scroll.set_hexpand(True)
        scroll.set_propagate_natural_width(False)

        nav_col = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=0)

        # Group 1: 资料库
        nav_col.append(self._make_group_label("资料库"))
        g1 = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=int(sb.NAV_GAP))
        g1.set_margin_bottom(int(sb.NAV_GROUP_BOTTOM_SPACING))
        for sec, title, glyph in (
            (V15LibraryNavSection.all_items(), "所有记录", "all_items"),
            (V15LibraryNavSection.pinned(), "已固定", "pin"),
            (V15LibraryNavSection.recent(), "最近记录", "clock"),
        ):
            btn = _V15SidebarNavButton(sec, title, glyph_name=glyph, on_select=self._handle_select)
            self._buttons[sec] = btn
            g1.append(btn)
        nav_col.append(g1)

        # Group 2: 内容类型 (fixed 9 concrete LogicalCategories)
        nav_col.append(self._make_group_label("内容类型"))
        g2 = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=int(sb.NAV_GAP))
        for cat in FILTERABLE_LOGICAL_CATEGORIES:
            sec = V15LibraryNavSection.for_category(cat)
            btn = _V15SidebarNavButton(sec, cat.label, category=cat, on_select=self._handle_select)
            self._buttons[sec] = btn
            g2.append(btn)
        nav_col.append(g2)

        scroll.set_child(nav_col)
        self._inner.append(scroll)

        # Bottom pinned: ONLY "高级设置" (strictly NO "本地资料库" block or global footer!)
        bottom = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=0)
        bottom.set_margin_top(10)
        sec_settings = V15LibraryNavSection.settings()
        self._settings_btn = _V15SidebarNavButton(
            sec_settings,
            "高级设置",
            glyph_name="settings",
            on_select=self._handle_select,
        )
        self._buttons[sec_settings] = self._settings_btn
        bottom.append(self._settings_btn)
        self._inner.append(bottom)

        self.set_active_section(self._active_section)
        self.apply_theme(self._is_dark)

    @staticmethod
    def _make_group_label(text: str) -> Gtk.Label:
        sb = V15LibTokens.Sidebar
        lbl = Gtk.Label(label=text)
        lbl.add_css_class("v15-lib-group-label")
        lbl.set_xalign(0.0)
        lbl.set_margin_start(int(sb.GROUP_LABEL_PADDING_H))
        lbl.set_margin_end(int(sb.GROUP_LABEL_PADDING_H))
        lbl.set_margin_bottom(int(sb.GROUP_LABEL_PADDING_BOTTOM))
        return lbl

    def do_dispose(self) -> None:
        if self._inner is not None:
            self._inner.unparent()
            self._inner = None  # type: ignore[assignment]
        Gtk.Widget.do_dispose(self)

    def do_size_allocate(self, width: int, height: int, baseline: int) -> None:
        if self._inner is None:
            return
        fixed_w = int(V15LibTokens.Layout.SIDEBAR_WIDTH)
        self._inner.measure(Gtk.Orientation.HORIZONTAL, height)
        shift_x = -(1.0 - self._collapse_progress) * 14.0
        t = Gsk.Transform.new().translate(Graphene.Point().init(shift_x, 0.0)) if abs(shift_x) > 0.1 else None
        self._inner.allocate(fixed_w, height, baseline, t)

    def do_measure(self, orientation: Gtk.Orientation, for_size: int) -> tuple[int, int, int, int]:
        if orientation == Gtk.Orientation.HORIZONTAL:
            return (0, int(V15LibTokens.Layout.SIDEBAR_WIDTH), -1, -1)
        if self._inner is not None:
            return self._inner.measure(orientation, for_size)
        return (0, 0, -1, -1)

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 1.0 or h < 1.0:
            return
        p = V15LibTokens.palette(self._is_dark)
        rect = Graphene.Rect().init(0.0, 0.0, w, h)
        p0, p1 = css_gradient_points(p.sidebar_grad_degrees, w, h)
        stops = [
            make_gsk_stop(0.0, p.sidebar_grad_start),
            make_gsk_stop(p.sidebar_grad_end_loc, p.sidebar_grad_end),
        ]
        if p.sidebar_grad_end_loc < 1.0:
            stops.append(make_gsk_stop(1.0, p.sidebar_grad_end))
        snapshot.append_linear_gradient(rect, p0, p1, stops)

        if self._inner is not None and self._collapse_progress > 0.01:
            if self._collapse_progress < 0.995:
                snapshot.push_opacity(max(0.0, min(1.0, self._collapse_progress)))
                self.snapshot_child(self._inner, snapshot)
                snapshot.pop()
            else:
                self.snapshot_child(self._inner, snapshot)

        # 1px functional pane divider on right edge (never a decorative status bar)
        snapshot.append_color(p.line.to_gdk(), Graphene.Rect().init(max(0.0, w - 1.0), 0.0, 1.0, h))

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

    def set_active_section(self, section: V15LibraryNavSection) -> None:
        self._active_section = section
        for sec, btn in self._buttons.items():
            btn.set_selected(sec == section)

    def update_counts(
        self,
        *,
        total_count: int,
        pinned_count: int,
        recent_count: int,
        category_counts: dict[LogicalCategory, int],
    ) -> None:
        self._buttons[V15LibraryNavSection.all_items()].set_count(total_count)
        self._buttons[V15LibraryNavSection.pinned()].set_count(pinned_count)
        self._buttons[V15LibraryNavSection.recent()].set_count(recent_count)
        for cat in FILTERABLE_LOGICAL_CATEGORIES:
            self._buttons[V15LibraryNavSection.for_category(cat)].set_count(category_counts.get(cat, 0))
        self._settings_btn.set_count(None)

    def apply_theme(self, is_dark: bool) -> None:
        self._is_dark = bool(is_dark)
        self._brand.apply_theme(self._is_dark)
        for btn in self._buttons.values():
            btn.apply_theme(self._is_dark)
        self.queue_draw()

    def _handle_select(self, section: V15LibraryNavSection) -> None:
        if self.on_select is not None:
            self.on_select(section)
