"""GNOME/V15 Native Library tokens, local prefs, pure GSK glyphs, reusable controls, and scoped CSS.

Implements `docs/architecture/lumen-v15-exact-tokens.md`, `body[data-platform=gnome]` from
`docs/design/v15/paste-lumen-v15.html`, and `README-Lumen-V15.md` §5, §6, §13.1, §17.3, §18.3, §19.2:
- GNOME content baseline: `'Adwaita Sans', 'Cantarell', 'Noto Sans', 'Noto Sans CJK SC', sans-serif`,
  window corner radius `13px`, title row `48px`, light accent `#4e79c4` / dark `#a0b0ff`.
- Sidebar `192px`, nav item `39px` / radius `9px` / `12px`, history row `52px` / radius `8px` +
  `105deg` selected gradient (ZERO left colored accent bar).
- Search `32px` height / width `clamp(140px, 19%, 285px)`, Inspector `clamp(330px, 48%, 620px)` +
  `5px` splitter, continuous `380ms cubic-bezier(.28, .58, .26, 1)` pane collapse.
"""

from __future__ import annotations

import json
import os
from dataclasses import dataclass
from enum import Enum
from pathlib import Path
from typing import Callable, Optional

from gi.repository import Graphene, Gsk

from ..capabilities import Gdk, GLib, Gtk
from .glyphs import V15Glyphs, _append_circle, _append_rounded_rect_stroke, _append_stroke_d, parse_svg_path
from .identity import LogicalCategory
from .materials import append_rounded_border, append_rounded_shadow, make_rounded_rect
from .tokens import ColorRGBA, V15Color, V15CubicBezier, V15Motion, V15ShadowSpec, V15Tokens


# ---------------------------------------------------------------------------
# Navigation, View Mode, Sort Mode & Local Library Preferences
# ---------------------------------------------------------------------------


@dataclass(frozen=True)
class V15LibraryNavSection:
    kind: str  # "all" | "pinned" | "recent" | "category" | "settings"
    category: Optional[LogicalCategory] = None

    @classmethod
    def all_items(cls) -> "V15LibraryNavSection":
        return cls("all", None)

    @classmethod
    def pinned(cls) -> "V15LibraryNavSection":
        return cls("pinned", None)

    @classmethod
    def recent(cls) -> "V15LibraryNavSection":
        return cls("recent", None)

    @classmethod
    def for_category(cls, cat: LogicalCategory) -> "V15LibraryNavSection":
        return cls("category", cat)

    @classmethod
    def settings(cls) -> "V15LibraryNavSection":
        return cls("settings", None)

    @property
    def page_title(self) -> str:
        if self.kind == "all":
            return "剪贴板历史"
        if self.kind == "pinned":
            return "已固定"
        if self.kind == "recent":
            return "最近记录"
        if self.kind == "category" and self.category is not None:
            return self.category.label
        return "高级设置"

    @property
    def page_subtitle(self) -> str:
        if self.kind == "settings":
            return "让每一次呼出，都符合你的习惯。"
        return "所有灵感，触手可及。"

    @property
    def section_heading(self) -> str:
        if self.kind == "all":
            return "全部内容"
        if self.kind == "pinned":
            return "固定收藏"
        if self.kind == "recent":
            return "近期内容"
        if self.kind == "category" and self.category is not None:
            return self.category.label
        return "高级设置"


class V15LibraryViewMode(Enum):
    LIST = "list"
    GALLERY = "gallery"


class V15LibrarySortMode(Enum):
    NEWEST = "newest"
    OLDEST = "oldest"
    TITLE_ASC = "titleAsc"

    @property
    def label(self) -> str:
        return {
            V15LibrarySortMode.NEWEST: "最新优先",
            V15LibrarySortMode.OLDEST: "最早优先",
            V15LibrarySortMode.TITLE_ASC: "按标题",
        }[self]


class V15LibraryPrefs:
    """Persistent Linux Library UI preferences (never mutates server schema)."""

    DEFAULT_ORBIT_HOTKEY = "Alt+V"
    SUPPORTED_ORBIT_HOTKEYS: tuple[str, ...] = ("Alt+V", "Ctrl+Shift+V", "Ctrl+Alt+V")
    DEFAULT_EXCLUDED_APPS: tuple[str, ...] = ("1Password", "KeePassXC", "Bitwarden")

    _cache: Optional[dict[str, object]] = None

    @staticmethod
    def _path() -> Path:
        xdg = (os.environ.get("XDG_CONFIG_HOME") or "").strip()
        base = Path(os.path.expanduser(xdg)) if xdg else (Path.home() / ".config")
        return base / "ai-home" / "lumen-v15-library.json"

    @classmethod
    def _load(cls) -> dict[str, object]:
        if cls._cache is not None:
            return cls._cache
        data: dict[str, object] = {}
        try:
            p = cls._path()
            if p.is_file():
                raw = json.loads(p.read_text(encoding="utf-8"))
                if isinstance(raw, dict):
                    data = raw
        except (OSError, ValueError, TypeError):
            data = {}
        cls._cache = data
        return data

    @classmethod
    def _save(cls) -> None:
        if cls._cache is None:
            return
        try:
            p = cls._path()
            p.parent.mkdir(parents=True, exist_ok=True)
            p.write_text(json.dumps(cls._cache, ensure_ascii=False, indent=2), encoding="utf-8")
        except OSError:
            pass

    @classmethod
    def orbit_hotkey(cls) -> str:
        raw = str(cls._load().get("orbit_hotkey") or "").strip()
        return raw if raw in cls.SUPPORTED_ORBIT_HOTKEYS else cls.DEFAULT_ORBIT_HOTKEY

    @classmethod
    def set_orbit_hotkey(cls, value: str) -> None:
        clean = value.strip() or cls.DEFAULT_ORBIT_HOTKEY
        cls._load()["orbit_hotkey"] = clean
        cls._save()

    @classmethod
    def excluded_apps(cls) -> list[str]:
        raw = cls._load().get("excluded_apps")
        if isinstance(raw, list):
            return [str(x).strip() for x in raw if str(x).strip()]
        return list(cls.DEFAULT_EXCLUDED_APPS)

    @classmethod
    def set_excluded_apps(cls, apps: list[str]) -> None:
        seen: set[str] = set()
        cleaned: list[str] = []
        for a in apps:
            t = a.strip()
            if t and t.lower() not in seen:
                seen.add(t.lower())
                cleaned.append(t)
        cls._load()["excluded_apps"] = cleaned
        cls._save()

    @classmethod
    def saved_inspector_width(cls) -> Optional[float]:
        raw = cls._load().get("inspector_width")
        if isinstance(raw, (int, float)) and raw >= 200:
            return float(raw)
        return None

    @classmethod
    def set_saved_inspector_width(cls, width: Optional[float]) -> None:
        d = cls._load()
        if width is None:
            d.pop("inspector_width", None)
        else:
            d["inspector_width"] = round(float(width), 1)
        cls._save()

    @classmethod
    def view_mode(cls) -> V15LibraryViewMode:
        raw = str(cls._load().get("view_mode") or "list")
        return V15LibraryViewMode.GALLERY if raw == "gallery" else V15LibraryViewMode.LIST

    @classmethod
    def set_view_mode(cls, mode: V15LibraryViewMode) -> None:
        cls._load()["view_mode"] = mode.value
        cls._save()

    @classmethod
    def sort_mode(cls) -> V15LibrarySortMode:
        raw = str(cls._load().get("sort_mode") or "newest")
        for m in V15LibrarySortMode:
            if m.value == raw:
                return m
        return V15LibrarySortMode.NEWEST

    @classmethod
    def set_sort_mode(cls, mode: V15LibrarySortMode) -> None:
        cls._load()["sort_mode"] = mode.value
        cls._save()


# ---------------------------------------------------------------------------
# Exact GNOME / V15 Native Library Visual Tokens
# ---------------------------------------------------------------------------


@dataclass(frozen=True)
class V15LibPalette:
    bg: ColorRGBA
    panel: ColorRGBA
    ink: ColorRGBA
    muted: ColorRGBA
    line: ColorRGBA
    accent: ColorRGBA
    secondary_text: ColorRGBA
    danger: ColorRGBA
    danger_hover_bg: ColorRGBA
    danger_press_bg: ColorRGBA
    icon_hover_bg: ColorRGBA
    sidebar_grad_start: ColorRGBA
    sidebar_grad_end: ColorRGBA
    sidebar_grad_degrees: float
    sidebar_grad_end_loc: float
    nav_text: ColorRGBA
    nav_selected_bg: ColorRGBA
    nav_selected_text: ColorRGBA
    nav_selected_top_highlight: Optional[ColorRGBA]
    nav_hover_bg: ColorRGBA
    nav_group_label: ColorRGBA
    nav_count_text: ColorRGBA
    row_selected_grad_start: ColorRGBA
    row_selected_grad_end: ColorRGBA
    row_selected_border: ColorRGBA
    row_hover_bg: ColorRGBA
    gallery_card_start: ColorRGBA
    gallery_card_end: ColorRGBA
    gallery_card_border: ColorRGBA
    gallery_card_selected_border: ColorRGBA
    preview_well_bg: ColorRGBA
    code_well_bg: ColorRGBA
    code_text: ColorRGBA
    code_line_number: ColorRGBA
    search_bg: ColorRGBA
    search_border: ColorRGBA
    search_icon_color: ColorRGBA
    search_kbd_bg: ColorRGBA
    search_kbd_fg: ColorRGBA
    view_tool_on_bg: ColorRGBA
    view_tool_on_fg: ColorRGBA


class V15LibTokens:
    """Verbatim V15 App Management Window tokens with GNOME Linux platform overrides."""

    LIGHT = V15LibPalette(
        bg=V15Tokens.PlatformGNOME.BG_LIGHT,          # #f9fafc
        panel=V15Tokens.PlatformGNOME.PANEL_LIGHT,    # #f1f3f7
        ink=V15Tokens.PlatformGNOME.INK_LIGHT,        # #202634
        muted=V15Tokens.PlatformGNOME.MUTED_LIGHT,    # #7a8190
        line=V15Tokens.PlatformGNOME.LINE_LIGHT,      # #e2e6ee
        accent=V15Tokens.PlatformGNOME.ACCENT_LIGHT,  # #4e79c4 (GNOME override)
        secondary_text=V15Color.hex("#586b83"),
        danger=V15Color.hex("#b34759"),
        danger_hover_bg=V15Color.hex("#b94c6014"),
        danger_press_bg=V15Color.hex("#b94c6026"),
        icon_hover_bg=V15Color.hex("#8192bf20"),
        sidebar_grad_start=V15Color.hex("#ecf1fa"),
        sidebar_grad_end=V15Color.hex("#f6f8fc"),
        sidebar_grad_degrees=155.0,
        sidebar_grad_end_loc=0.70,
        nav_text=V15Color.hex("#65738a"),
        nav_selected_bg=V15Color.hex("#dfe7fa"),
        nav_selected_text=V15Color.hex("#3f65c5"),
        nav_selected_top_highlight=V15Color.hex("#ffffff99"),
        nav_hover_bg=V15Color.hex("#dce5f280"),
        nav_group_label=V15Color.hex("#8a98ad"),
        nav_count_text=V15Color.hex("#93a0b5"),
        row_selected_grad_start=V15Color.hex("#8295e529"),
        row_selected_grad_end=V15Color.hex("#8194e119"),
        row_selected_border=V15Color.hex("#8194e145"),
        row_hover_bg=V15Color.hex("#8095bc12"),
        gallery_card_start=V15Color.hex("#ffffff"),
        gallery_card_end=V15Color.hex("#f2f5fb"),
        gallery_card_border=V15Color.hex("#e2e6ee"),
        gallery_card_selected_border=V15Color.hex("#4e79c4"),
        preview_well_bg=V15Color.hex("#f1f3f7"),
        code_well_bg=V15Color.hex("#1b2537"),
        code_text=V15Color.hex("#e2ecff"),
        code_line_number=V15Color.hex("#6a7d9d"),
        search_bg=V15Color.hex("#f1f3f7"),            # var(--a-panel) per exact-tokens
        search_border=V15Color.hex("#e2e6ee"),        # var(--a-line)
        search_icon_color=V15Color.hex("#8292aa"),
        search_kbd_bg=V15Color.hex("#e5eaf3"),
        search_kbd_fg=V15Color.hex("#7a8190"),
        view_tool_on_bg=V15Color.hex("#dfe7fa"),
        view_tool_on_fg=V15Color.hex("#4e79c4"),
    )

    DARK = V15LibPalette(
        bg=V15Tokens.PlatformGNOME.BG_DARK,           # #171b25
        panel=V15Tokens.PlatformGNOME.PANEL_DARK,     # #202531
        ink=V15Tokens.PlatformGNOME.INK_DARK,         # #e9edf7
        muted=V15Tokens.PlatformGNOME.MUTED_DARK,     # #8d98aa
        line=V15Tokens.PlatformGNOME.LINE_DARK,       # #303746
        accent=V15Tokens.PlatformGNOME.ACCENT_DARK,   # #a0b0ff
        secondary_text=V15Color.hex("#a5b7cd"),
        danger=V15Color.hex("#f0a0ab"),
        danger_hover_bg=V15Color.hex("#f0a0ab1f"),
        danger_press_bg=V15Color.hex("#f0a0ab33"),
        icon_hover_bg=V15Color.hex("#8192bf24"),
        sidebar_grad_start=V15Color.hex("#18263a"),
        sidebar_grad_end=V15Color.hex("#121b2a"),
        sidebar_grad_degrees=145.0,
        sidebar_grad_end_loc=1.00,
        nav_text=V15Color.hex("#9cacc5"),
        nav_selected_bg=V15Color.hex("#263e64"),
        nav_selected_text=V15Color.hex("#c0d2ff"),
        nav_selected_top_highlight=None,
        nav_hover_bg=V15Color.hex("#8192bf13"),
        nav_group_label=V15Color.hex("#8a98ad"),
        nav_count_text=V15Color.hex("#8d98aa"),
        row_selected_grad_start=V15Color.hex("#8295e52e"),
        row_selected_grad_end=V15Color.hex("#8194e118"),
        row_selected_border=V15Color.hex("#8194e145"),
        row_hover_bg=V15Color.hex("#8095bc18"),
        gallery_card_start=V15Color.hex("#232b3c"),
        gallery_card_end=V15Color.hex("#1c2331"),
        gallery_card_border=V15Color.hex("#303746"),
        gallery_card_selected_border=V15Color.hex("#a0b0ff"),
        preview_well_bg=V15Color.hex("#202531"),
        code_well_bg=V15Color.hex("#121927"),
        code_text=V15Color.hex("#e2ecff"),
        code_line_number=V15Color.hex("#6a7d9d"),
        search_bg=V15Color.hex("#202531"),
        search_border=V15Color.hex("#303746"),
        search_icon_color=V15Color.hex("#8292aa"),
        search_kbd_bg=V15Color.hex("#2b3a51"),
        search_kbd_fg=V15Color.hex("#a2b3cf"),
        view_tool_on_bg=V15Color.hex("#2b4166"),
        view_tool_on_fg=V15Color.hex("#b2c7ff"),
    )

    @classmethod
    def palette(cls, is_dark: bool) -> V15LibPalette:
        return cls.DARK if is_dark else cls.LIGHT

    class Layout:
        TITLE_ROW_HEIGHT = 48.0          # GNOME body[data-platform=gnome] grid-template-rows: 48px
        WINDOW_CORNER_RADIUS = 13.0      # GNOME body[data-platform=gnome] border-radius: 13px
        SIDEBAR_WIDTH = 192.0            # --side-w: 192px
        INSPECTOR_MIN_WIDTH = 330.0      # --detail-w: clamp(330px, 48%, 620px)
        INSPECTOR_MAX_WIDTH = 620.0
        INSPECTOR_DEFAULT_RATIO = 0.48
        SPLITTER_WIDTH = 5.0             # .splitter { width: 5px }
        CONTENT_MIN_WIDTH = 320.0
        DEFAULT_WINDOW_WIDTH = 1160
        DEFAULT_WINDOW_HEIGHT = 780
        MIN_WINDOW_WIDTH = 760
        MIN_WINDOW_HEIGHT = 520

        PANE_COLLAPSE_DURATION = 0.38    # 380ms cubic-bezier(.28,.58,.26,1)
        PANE_COLLAPSE_CURVE = V15CubicBezier(0.28, 0.58, 0.26, 1.0)
        PANE_COLLAPSE_SHIFT_X = 12.0

        @classmethod
        def clamped_inspector_width(cls, preferred: Optional[float], available_body_width: float) -> float:
            max_by_body = max(cls.INSPECTOR_MIN_WIDTH, available_body_width - cls.CONTENT_MIN_WIDTH - cls.SPLITTER_WIDTH)
            ceiling = min(cls.INSPECTOR_MAX_WIDTH, max_by_body)
            raw = preferred if preferred is not None else round(available_body_width * cls.INSPECTOR_DEFAULT_RATIO)
            return max(cls.INSPECTOR_MIN_WIDTH, min(ceiling, raw))

    class Sidebar:
        PADDING_TOP = 23.0
        PADDING_RIGHT = 15.0
        PADDING_BOTTOM = 15.0
        PADDING_LEFT = 17.0
        NAV_GAP = 3.0
        NAV_GROUP_BOTTOM_SPACING = 25.0
        BUTTON_HEIGHT = 39.0
        BUTTON_GAP = 10.0
        BUTTON_PADDING_H = 10.0
        BUTTON_CORNER_RADIUS = 9.0
        BUTTON_FONT_SIZE = 12.0
        BUTTON_ICON_SIZE = 17.0
        COUNT_FONT_SIZE = 11.0
        GROUP_LABEL_FONT_SIZE = 10.0
        GROUP_LABEL_PADDING_H = 10.0
        GROUP_LABEL_PADDING_BOTTOM = 8.0

        BRAND_MARK_SIZE = 29.0
        BRAND_MARK_CORNER_RADIUS = 13.0
        BRAND_MARK_GLYPH_SIZE = 19.0
        BRAND_MARK_GRAD_DEGREES = 145.0
        BRAND_MARK_GRAD_STOPS = (
            (0.00, V15Color.hex("#bce9ff")),
            (0.55, V15Color.hex("#8199fa")),
            (1.00, V15Color.hex("#b9a0fd")),
        )
        BRAND_MARK_SHADOW = V15ShadowSpec(0.0, 4.0, 16.0, V15Color.hex("#84b5ff50"))
        BRAND_GAP = 11.0
        BRAND_PADDING_H = 4.0
        BRAND_PADDING_BOTTOM = 20.0
        BRAND_TITLE_FONT_SIZE = 15.0

    class Toolbar:
        PADDING_TOP = 20.0
        PADDING_RIGHT = 20.0
        PADDING_BOTTOM = 15.0
        PADDING_LEFT = 20.0
        GAP = 12.0
        ACTIONS_GAP = 9.0

        TITLE_FONT_SIZE = 23.0
        SUB_FONT_SIZE = 12.0
        SUB_MARGIN_TOP = 4.0

        # `.native-search` exact tokens: height 32, width clamp(140px, 19vw, 285px), radius 8
        SEARCH_HEIGHT = 32.0
        SEARCH_MIN_WIDTH = 140.0
        SEARCH_MAX_WIDTH = 285.0
        SEARCH_VIEWPORT_RATIO = 0.19
        SEARCH_PADDING_H = 8.0
        SEARCH_GAP = 7.0
        SEARCH_CORNER_RADIUS = 8.0
        SEARCH_FOCUS_BORDER = V15Color.hex("#8ea1ec")
        SEARCH_FOCUS_RING = V15Color.hex("#8095ee50")

        PRIMARY_BG = V15Color.hex("#4e79c4")          # GNOME accent primary CTA
        PRIMARY_HOVER_BG = V15Color.hex("#3f67b0")
        PRIMARY_HEIGHT = 32.0
        PRIMARY_PADDING_H = 13.0
        PRIMARY_CORNER_RADIUS = 8.0
        PRIMARY_FONT_SIZE = 12.0
        PRIMARY_GAP = 6.0
        PRIMARY_GLYPH_SIZE = 15.0
        PRIMARY_SHADOW = V15ShadowSpec(0.0, 3.0, 10.0, V15Color.hex("#4e79c430"))

        SECTION_HEAD_HEIGHT = 30.0
        SECTION_HEAD_MARGIN_BOTTOM = 10.0
        VIEW_TOOLS_GAP = 5.0
        VIEW_TOOLS_BTN_SIZE = 30.0
        VIEW_TOOLS_BTN_RADIUS = 9.0
        VIEW_TOOLS_GLYPH_SIZE = 16.0

        @classmethod
        def search_width(cls, window_width: float, workspace_width: Optional[float] = None) -> float:
            raw = round(window_width * cls.SEARCH_VIEWPORT_RATIO)
            if workspace_width is not None and workspace_width > 0:
                # Preserve full title ("剪贴板历史") + subtitle + primary CTA breathing room
                max_for_workspace = max(cls.SEARCH_MIN_WIDTH, round(workspace_width - 310.0))
                raw = min(raw, max_for_workspace)
            return max(cls.SEARCH_MIN_WIDTH, min(cls.SEARCH_MAX_WIDTH, raw))

    class History:
        ROW_HEIGHT = 52.0
        ROW_GAP = 7.0
        ROW_PADDING_V = 6.0
        ROW_PADDING_H = 9.0
        ROW_CORNER_RADIUS = 8.0
        ROW_BORDER_WIDTH = 1.0
        ROW_SELECTED_GRAD_DEGREES = 105.0
        ROW_THUMB_SIZE = 28.0
        ROW_THUMB_ICON_SIZE = 24.0
        ROW_THUMB_CORNER_RADIUS = 6.0
        ROW_SOURCE_ICON_SIZE = 16.0
        ROW_NARROW_SOURCE_COLLAPSE_WIDTH = 440.0
        GROUP_HEADER_HEIGHT = 28.0

        GALLERY_PADDING_H = 15.0
        GALLERY_MIN_CARD_WIDTH = 155.0
        GALLERY_CARD_HEIGHT = 170.0
        GALLERY_GAP = 11.0
        GALLERY_CORNER_RADIUS = 10.0

    class Inspector:
        TOOLBAR_HEIGHT = 48.0
        TOOLBAR_PADDING_H = 17.0
        TOOLBAR_GAP = 5.0
        TOOLBAR_BUTTON_SIZE = 32.0
        TOOLBAR_GLYPH_SIZE = 18.0
        TOOLBAR_BUTTON_RADIUS = 9.0
        TOOLBAR_TYPE_GLYPH_SIZE = 19.0

        COPY_MIN_WIDTH = 88.0
        COPY_MAX_WIDTH = 112.0
        COPY_HEIGHT = 34.0
        COPY_CORNER_RADIUS = 9.0
        COPY_GLYPH_SIZE = 16.0
        COPY_FONT_SIZE = 12.0
        COPY_GAP = 7.0
        COPY_PADDING_H = 13.0
        COPY_GRAD_START = V15Color.hex("#687bd2")
        COPY_GRAD_END = V15Color.hex("#5265ba")
        COPY_HOVER_GRAD_START = V15Color.hex("#7588db")
        COPY_HOVER_GRAD_END = V15Color.hex("#5c70c5")
        COPY_SUCCESS_BG = V15Color.hex("#2f8f63")
        COPY_ERROR_BG = V15Color.hex("#b34759")
        COPY_FEEDBACK_RESET_MS = 1100

        CONTENT_PADDING_H = 20.0
        BOTTOM_BAR_HEIGHT = 56.0


# ---------------------------------------------------------------------------
# Pure GSK Library Operation Glyphs (24×24 Grid, stroke-width 1.65)
# ---------------------------------------------------------------------------

_LIB_EXTRA_PATHS: dict[str, str] = {
    "orbit": "M3.5 14.5h17M4.5 19h15M6.5 11h11M8.5 7.5h7",
    "all_items": "M4.5 6.5h15M4.5 12h15M4.5 17.5h15",
    "clock": "M12 7.5v4.8l3.2 1.9",
    "settings": "M12 15.2a3.2 3.2 0 1 0 0-6.4 3.2 3.2 0 0 0 0 6.4ZM19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1Z",
    "sun": "M12 2.5v2.2M12 19.3v2.2M4.9 4.9l1.6 1.6M17.5 17.5l1.6 1.6M2.5 12h2.2M19.3 12h2.2M4.9 19.1l1.6-1.6M17.5 6.5l1.6-1.6",
    "moon": "M20 14.5A8.2 8.2 0 0 1 9.5 4a8.2 8.2 0 1 0 10.5 10.5Z",
    "eye": "M2.5 12s3.6-6.5 9.5-6.5S21.5 12 21.5 12s-3.6 6.5-9.5 6.5S2.5 12 2.5 12Z",
    "sort": "M4.5 7h15M7.5 12h9M10.5 17h3",
    "undo": "M9 7.5 4.5 12 9 16.5M5.2 12h9.3a4.5 4.5 0 0 1 0 9H12",
    "folder": "M3.5 7.2a2 2 0 0 1 2-2h4.2l1.8 2h7a2 2 0 0 1 2 2v8.1a2 2 0 0 1-2 2h-13a2 2 0 0 1-2-2V7.2Z",
    "sync": "M20 11a8 8 0 0 0-14.5-4.3M4 4v3.5h3.5M4 13a8 8 0 0 0 14.5 4.3M20 20v-3.5h-3.5",
}


class V15LibGlyphs:
    """Extends `V15Glyphs` with Native Library toolbar & navigation vector icons."""

    @staticmethod
    def append(
        snapshot: Gtk.Snapshot,
        name: str,
        size: float,
        color: ColorRGBA,
        stroke_width: float = 1.65,
        filled: bool = False,
    ) -> None:
        scale = size / 24.0
        snapshot.save()
        snapshot.scale(scale, scale)

        if name == "sidebar_toggle":
            _append_rounded_rect_stroke(snapshot, 3.5, 4.5, 17.0, 15.0, 2.5, color, stroke_width)
            _append_stroke_d(snapshot, "M9.5 4.5v15", color, stroke_width)
            if filled:
                snapshot.append_color(color.scaled_alpha(0.24).to_gdk(), Graphene.Rect().init(4.4, 5.4, 4.6, 13.2))
            _append_stroke_d(snapshot, "M5.6 8.5h2.1M5.6 12h2.1M5.6 15.5h2.1", color, 1.35)
        elif name == "inspector_toggle":
            _append_rounded_rect_stroke(snapshot, 3.5, 4.5, 17.0, 15.0, 2.5, color, stroke_width)
            _append_stroke_d(snapshot, "M14.5 4.5v15", color, stroke_width)
            if filled:
                snapshot.append_color(color.scaled_alpha(0.24).to_gdk(), Graphene.Rect().init(15.0, 5.4, 4.6, 13.2))
            _append_stroke_d(snapshot, "M16.3 8.5h2.1M16.3 12h2.1M16.3 15.5h2.1", color, 1.35)
        elif name == "orbit":
            _append_rounded_rect_stroke(snapshot, 3.5, 4.5, 17.0, 15.0, 2.5, color, stroke_width)
            _append_stroke_d(snapshot, "M3.5 14.5h17", color, stroke_width)
            snapshot.append_color(color.scaled_alpha(0.20).to_gdk(), Graphene.Rect().init(4.4, 15.1, 15.2, 3.6))
            _append_stroke_d(snapshot, "M7 17h2.4M10.8 17h2.4M14.6 17h2.4", color, 1.5)
        elif name == "clock":
            _append_circle(snapshot, 12.0, 12.0, 8.2, color, fill=False, stroke_width=stroke_width)
            _append_stroke_d(snapshot, _LIB_EXTRA_PATHS["clock"], color, stroke_width)
        elif name == "sun":
            _append_circle(snapshot, 12.0, 12.0, 4.2, color, fill=False, stroke_width=stroke_width)
            _append_stroke_d(snapshot, _LIB_EXTRA_PATHS["sun"], color, stroke_width)
        elif name == "eye":
            _append_stroke_d(snapshot, _LIB_EXTRA_PATHS["eye"], color, stroke_width)
            _append_circle(snapshot, 12.0, 12.0, 2.6, color, fill=False, stroke_width=stroke_width)
        elif name == "pin" and filled:
            p = parse_svg_path("M15.2 4.3 19.7 8.8 18.2 10.3l-.9-.5-3.4 3.4.5 2.7-1.4 1.4-3.7-3.7-4.6 4.6-1-1 4.6-4.6-3.7-3.7 1.4-1.4 2.7.5 3.4-3.4-.5-.9Z")
            if p is not None:
                snapshot.append_fill(p, Gsk.FillRule.WINDING, color.to_gdk())
            else:
                V15Glyphs.append_action(snapshot, "pin", size=24.0, color=color, stroke_width=stroke_width)
        elif name in _LIB_EXTRA_PATHS:
            _append_stroke_d(snapshot, _LIB_EXTRA_PATHS[name], color, stroke_width)
        else:
            snapshot.restore()
            V15Glyphs.append_action(snapshot, name, size=size, color=color, stroke_width=stroke_width)
            return

        snapshot.restore()


# ---------------------------------------------------------------------------
# Reusable Pure GTK4/GSK Library Controls
# ---------------------------------------------------------------------------


class V15LibIconButton(Gtk.Widget):
    """Compact optical icon button matching `.nicon` / `.iconbtn` (no heavy GTK chrome)."""

    def __init__(
        self,
        glyph: str,
        *,
        size: int = 32,
        glyph_size: float = 17.0,
        radius: float = 9.0,
        tooltip: str = "",
        is_danger: bool = False,
        is_pill_segment: bool = False,
        on_click: Optional[Callable[[], None]] = None,
    ) -> None:
        super().__init__()
        self._glyph = glyph
        self._size = int(size)
        self._glyph_size = float(glyph_size)
        self._radius = float(radius)
        self._is_danger = bool(is_danger)
        self._is_pill_segment = bool(is_pill_segment)
        self.on_click = on_click

        self._is_dark = V15Motion.is_dark_theme()
        self._is_active = False
        self._is_hovered = False
        self._is_pressed = False
        self._is_enabled = True

        self.set_size_request(self._size, self._size)
        self.set_halign(Gtk.Align.CENTER)
        self.set_valign(Gtk.Align.CENTER)
        self.set_focusable(True)
        self.set_accessible_role(Gtk.AccessibleRole.BUTTON)
        if tooltip:
            self.set_tooltip_text(tooltip)
            self.update_property([Gtk.AccessibleProperty.LABEL], [tooltip])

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

    def set_glyph(self, glyph: str) -> None:
        if self._glyph != glyph:
            self._glyph = glyph
            self.queue_draw()

    def set_active(self, active: bool) -> None:
        if self._is_active != bool(active):
            self._is_active = bool(active)
            self.queue_draw()

    def set_enabled(self, enabled: bool) -> None:
        self._is_enabled = bool(enabled)
        self.set_sensitive(self._is_enabled)
        self.set_opacity(1.0 if self._is_enabled else 0.42)
        self.queue_draw()

    def apply_theme(self, is_dark: bool) -> None:
        self._is_dark = bool(is_dark)
        self.queue_draw()

    def _on_enter(self, *_args: object) -> None:
        if self._is_enabled:
            self._is_hovered = True
            self.queue_draw()

    def _on_leave(self, *_args: object) -> None:
        self._is_hovered = False
        self._is_pressed = False
        self.queue_draw()

    def _on_pressed(self, *_args: object) -> None:
        if self._is_enabled:
            self._is_pressed = True
            self.queue_draw()

    def _on_released(self, _g: Gtk.GestureClick, _n: int, x: float, y: float) -> None:
        was = self._is_pressed
        self._is_pressed = False
        self.queue_draw()
        if was and self._is_enabled and -4 <= x <= self.get_width() + 4 and -4 <= y <= self.get_height() + 4:
            if self.on_click is not None:
                self.on_click()

    def _on_stopped(self, *_args: object) -> None:
        if self._is_pressed:
            self._is_pressed = False
            self.queue_draw()

    def _on_key_pressed(self, _ctrl: Gtk.EventControllerKey, keyval: int, _kc: int, _state: Gdk.ModifierType) -> bool:
        if self._is_enabled and keyval in (Gdk.KEY_Return, Gdk.KEY_KP_Enter, Gdk.KEY_space):
            if self.on_click is not None:
                self.on_click()
            return True
        return False

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 4.0 or h < 4.0:
            return
        p = V15LibTokens.palette(self._is_dark)

        bg: Optional[ColorRGBA] = None
        if self._is_danger:
            fg = p.danger if (self._is_hovered or self._is_pressed) else p.secondary_text
            if self._is_pressed:
                bg = p.danger_press_bg
            elif self._is_hovered:
                bg = p.danger_hover_bg
        elif self._is_active:
            fg = p.view_tool_on_fg if self._is_pill_segment else p.accent
            bg = p.view_tool_on_bg if self._is_pill_segment else p.icon_hover_bg
        elif self._is_hovered or self._is_pressed:
            fg = p.accent
            bg = p.icon_hover_bg
        else:
            fg = p.secondary_text

        snapshot.save()
        if self._is_pressed:
            cx, cy = w * 0.5, h * 0.5
            snapshot.translate(Graphene.Point().init(cx, cy))
            snapshot.scale(0.91, 0.91)
            snapshot.translate(Graphene.Point().init(-cx, -cy))

        if bg is not None and bg.a > 0.004:
            rr = make_rounded_rect(0.0, 0.0, w, h, self._radius)
            snapshot.push_rounded_clip(rr)
            snapshot.append_color(bg.to_gdk(), Graphene.Rect().init(0.0, 0.0, w, h))
            snapshot.pop()

        if self.has_visible_focus():
            append_rounded_border(snapshot, 0.5, 0.5, w - 1.0, h - 1.0, self._radius, 2.0, V15Color.hex("#6c9eff"))

        gx = (w - self._glyph_size) * 0.5
        gy = (h - self._glyph_size) * 0.5
        snapshot.translate(Graphene.Point().init(gx, gy))
        V15LibGlyphs.append(
            snapshot,
            self._glyph,
            size=self._glyph_size,
            color=fg,
            stroke_width=1.65,
            filled=self._is_active,
        )
        snapshot.restore()


class V15LibToggleSwitch(Gtk.Widget):
    """In-place sliding pill switch (`39×23`, knob `17px`, `220ms`, never rebuilt on toggle)."""

    def __init__(
        self,
        is_on: bool = False,
        *,
        label: str = "",
        on_toggle: Optional[Callable[[bool], None]] = None,
    ) -> None:
        super().__init__()
        self._is_on = bool(is_on)
        self._pos = 1.0 if self._is_on else 0.0
        self._pos_from = self._pos
        self._pos_to = self._pos
        self._anim_start_us = 0
        self._anim_dur_us = 0
        self._tick_id = 0
        self._is_dark = V15Motion.is_dark_theme()
        self.on_toggle = on_toggle

        self.set_size_request(39, 23)
        self.set_halign(Gtk.Align.END)
        self.set_valign(Gtk.Align.CENTER)
        self.set_focusable(True)
        self.set_accessible_role(Gtk.AccessibleRole.SWITCH)
        if label:
            self.update_property([Gtk.AccessibleProperty.LABEL], [label])

        click = Gtk.GestureClick.new()
        click.set_button(1)
        click.connect("released", self._on_released)
        self.add_controller(click)

        key = Gtk.EventControllerKey.new()
        key.connect("key-pressed", self._on_key)
        self.add_controller(key)
        self.connect("notify::has-focus", lambda *_: self.queue_draw())

    def do_dispose(self) -> None:
        if self._tick_id:
            try:
                self.remove_tick_callback(self._tick_id)
            except Exception:
                pass
            self._tick_id = 0
        Gtk.Widget.do_dispose(self)

    @property
    def is_on(self) -> bool:
        return self._is_on

    def apply_theme(self, is_dark: bool) -> None:
        self._is_dark = bool(is_dark)
        self.queue_draw()

    def set_on(self, value: bool, animated: bool = True) -> None:
        nxt = bool(value)
        self._is_on = nxt
        target = 1.0 if nxt else 0.0
        if not animated or not V15Motion.is_enabled() or not self.get_mapped():
            self._pos = self._pos_from = self._pos_to = target
            self._anim_dur_us = 0
            self.queue_draw()
            return
        self._pos_from = self._pos
        self._pos_to = target
        self._anim_start_us = GLib.get_monotonic_time()
        self._anim_dur_us = 220_000
        if not self._tick_id:
            self._tick_id = self.add_tick_callback(self._on_tick)

    def _toggle(self) -> None:
        self.set_on(not self._is_on, animated=True)
        if self.on_toggle is not None:
            self.on_toggle(self._is_on)

    def _on_released(self, _g: Gtk.GestureClick, _n: int, x: float, y: float) -> None:
        if -4 <= x <= self.get_width() + 4 and -4 <= y <= self.get_height() + 4:
            self._toggle()

    def _on_key(self, _ctrl: Gtk.EventControllerKey, keyval: int, _kc: int, _state: Gdk.ModifierType) -> bool:
        if keyval in (Gdk.KEY_Return, Gdk.KEY_KP_Enter, Gdk.KEY_space):
            self._toggle()
            return True
        return False

    def _on_tick(self, _w: Gtk.Widget, _clock: object) -> bool:
        if self._anim_dur_us <= 0:
            self._tick_id = 0
            return False
        now = GLib.get_monotonic_time()
        raw = max(0.0, min(1.0, (now - self._anim_start_us) / float(self._anim_dur_us)))
        eased = V15CubicBezier(0.2, 0.8, 0.2, 1.0).evaluate(raw)
        self._pos = self._pos_from + (self._pos_to - self._pos_from) * eased
        self.queue_draw()
        if raw >= 1.0:
            self._pos = self._pos_to
            self._anim_dur_us = 0
            self._tick_id = 0
            return False
        return True

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = 39.0
        h = 23.0
        r = h * 0.5
        off_c = V15Color.hex("#3c485e") if self._is_dark else V15Color.hex("#bac6d7")
        on_c = V15Color.hex("#6a8ee0") if self._is_dark else V15Color.hex("#4e79c4")
        track_c = V15Color.mix(off_c, on_c, self._pos)

        rr = make_rounded_rect(0.0, 0.0, w, h, r)
        snapshot.push_rounded_clip(rr)
        snapshot.append_color(track_c.to_gdk(), Graphene.Rect().init(0.0, 0.0, w, h))
        snapshot.pop()

        if self.has_visible_focus():
            append_rounded_border(snapshot, -1.0, -1.0, w + 2.0, h + 2.0, r + 1.0, 2.0, V15Color.hex("#6c9eff"))

        knob_d = 17.0
        kx = 3.0 + 16.0 * self._pos
        ky = 3.0
        append_rounded_shadow(snapshot, kx, ky, knob_d, knob_d, knob_d * 0.5, V15ShadowSpec(0.0, 1.0, 4.0, V15Color.hex("#00000033")))
        krr = make_rounded_rect(kx, ky, knob_d, knob_d, knob_d * 0.5)
        snapshot.push_rounded_clip(krr)
        snapshot.append_color(ColorRGBA(1.0, 1.0, 1.0, 1.0).to_gdk(), Graphene.Rect().init(kx, ky, knob_d, knob_d))
        snapshot.pop()


# ---------------------------------------------------------------------------
# Scoped V15 Library CSS Provider (`.v15-lib-*` only, GNOME platform overrides)
# ---------------------------------------------------------------------------


_V15_LIB_CSS = f"""
window.v15-lib-window {{
  font-family: {V15Tokens.PlatformGNOME.FONT_FAMILY};
  font-size: 13px;
  color: #202634;
  background-color: #f9fafc;
  border-radius: 13px;
}}

window.v15-lib-window.v15-dark {{
  color: #e9edf7;
  background-color: #171b25;
  border: 1px solid #303746;
}}

window.v15-lib-window headerbar.v15-lib-headerbar {{
  min-height: 48px;
  padding: 0 13px;
  background-image: none;
  background-color: #f1f3f7;
  color: #202634;
  border-bottom: 1px solid #e2e6ee;
  box-shadow: none;
}}

window.v15-lib-window.v15-dark headerbar.v15-lib-headerbar {{
  background-color: #202531;
  color: #e9edf7;
  border-bottom: 1px solid #303746;
}}

window.v15-lib-window.v15-dark headerbar.v15-lib-headerbar windowcontrols button {{
  color: #cdd8eb;
}}

window.v15-lib-window.v15-dark headerbar.v15-lib-headerbar windowcontrols button:hover {{
  background-color: rgba(160, 176, 255, 0.16);
  color: #ffffff;
}}

window.v15-lib-window headerbar.v15-lib-headerbar .title {{
  font-size: 13px;
  font-weight: 600;
  color: #202634;
}}

window.v15-lib-window.v15-dark headerbar.v15-lib-headerbar .title {{
  color: #e9edf7;
}}

.v15-lib-header-title {{
  font-size: 13px;
  font-weight: 600;
  color: #202634;
}}

.v15-dark .v15-lib-header-title {{
  color: #e9edf7;
}}

.v15-lib-page-title {{
  font-size: 23px;
  font-weight: 600;
  letter-spacing: -0.5px;
  color: #202634;
}}

.v15-dark .v15-lib-page-title {{
  color: #e9edf7;
}}

.v15-lib-page-sub {{
  font-size: 12px;
  color: #7a8190;
}}

.v15-dark .v15-lib-page-sub {{
  color: #8d98aa;
}}

.v15-lib-section-title {{
  font-size: 14px;
  font-weight: 600;
  color: #202634;
}}

.v15-dark .v15-lib-section-title {{
  color: #e9edf7;
}}

.v15-lib-muted {{
  font-size: 11px;
  color: #7a8190;
  font-feature-settings: "tnum";
}}

.v15-dark .v15-lib-muted {{
  color: #8d98aa;
}}

.v15-lib-group-label {{
  font-size: 10px;
  font-weight: 600;
  letter-spacing: 0.8px;
  color: #8a98ad;
}}

.v15-lib-search-entry {{
  background: transparent;
  border: none;
  box-shadow: none;
  outline: none;
  padding: 0;
  min-height: 0;
  font-size: 12px;
  color: #202634;
}}

.v15-dark .v15-lib-search-entry {{
  color: #e9edf7;
}}

.v15-lib-search-entry text {{
  background: transparent;
  color: #202634;
}}

.v15-dark .v15-lib-search-entry text {{
  color: #e9edf7;
}}

.v15-lib-kbd {{
  font-family: {V15Tokens.PlatformGNOME.MONO_FONT_FAMILY};
  font-size: 10px;
  padding: 2px 6px;
  border-radius: 5px;
  background-color: #e5eaf3;
  color: #7a8190;
}}

.v15-dark .v15-lib-kbd {{
  background-color: #2b3a51;
  color: #a2b3cf;
}}

.v15-lib-sort-dd > button {{
  background: transparent;
  border: none;
  box-shadow: none;
  padding: 3px 6px;
  min-height: 24px;
  font-size: 11px;
  color: #7a8190;
  border-radius: 6px;
}}

.v15-lib-sort-dd > button:hover {{
  background-color: rgba(129, 146, 191, 0.12);
  color: #202634;
}}

.v15-dark .v15-lib-sort-dd > button {{
  color: #8d98aa;
}}

.v15-dark .v15-lib-sort-dd > button:hover {{
  color: #e9edf7;
}}

.v15-lib-row-title {{
  font-size: 13px;
  font-weight: 600;
  color: #202634;
}}

.v15-dark .v15-lib-row-title {{
  color: #e9edf7;
}}

.v15-lib-row-sub {{
  font-size: 11px;
  color: #7a8190;
}}

.v15-dark .v15-lib-row-sub {{
  color: #8d98aa;
}}

.v15-lib-row-time {{
  font-size: 11px;
  color: #7a8190;
  font-feature-settings: "tnum";
}}

.v15-dark .v15-lib-row-time {{
  color: #8d98aa;
}}

.v15-lib-inspector-title {{
  font-size: 20px;
  font-weight: 600;
  color: #202634;
}}

.v15-dark .v15-lib-inspector-title {{
  color: #e9edf7;
}}

.v15-lib-inspector-body {{
  font-size: 13.5px;
  color: #202634;
}}

.v15-dark .v15-lib-inspector-body {{
  color: #e9edf7;
}}

.v15-lib-code-view {{
  font-family: {V15Tokens.PlatformGNOME.MONO_FONT_FAMILY};
  font-size: 12px;
  color: #e2ecff;
  background-color: #1b2537;
}}

.v15-dark .v15-lib-code-view {{
  background-color: #121927;
}}

.v15-lib-editor-view {{
  font-family: {V15Tokens.PlatformGNOME.FONT_FAMILY};
  font-size: 13px;
  color: #202634;
  background-color: #f1f3f7;
  padding: 10px;
}}

.v15-dark .v15-lib-editor-view {{
  color: #e9edf7;
  background-color: #202531;
}}

.v15-lib-secondary-btn {{
  background-image: none;
  background-color: #f1f3f7;
  color: #202634;
  border: 1px solid #e2e6ee;
  border-radius: 8px;
  padding: 5px 12px;
  min-height: 28px;
  font-size: 12px;
  font-weight: 500;
  box-shadow: none;
}}

.v15-lib-secondary-btn:hover {{
  background-color: #e7ecf6;
}}

.v15-dark .v15-lib-secondary-btn {{
  background-color: #202531;
  color: #e9edf7;
  border-color: #303746;
}}

.v15-dark .v15-lib-secondary-btn:hover {{
  background-color: #2a3142;
}}

.v15-lib-danger-btn {{
  background-image: none;
  background-color: transparent;
  color: #b34759;
  border: 1px solid rgba(179, 71, 89, 0.35);
  border-radius: 8px;
  padding: 5px 12px;
  min-height: 28px;
  font-size: 12px;
  font-weight: 500;
  box-shadow: none;
}}

.v15-lib-danger-btn:hover {{
  background-color: rgba(185, 76, 96, 0.10);
}}

.v15-dark .v15-lib-danger-btn {{
  color: #f0a0ab;
  border-color: rgba(240, 160, 171, 0.35);
}}

.v15-lib-primary-btn {{
  background-image: none;
  background-color: #4e79c4;
  color: #ffffff;
  border: none;
  border-radius: 8px;
  padding: 5px 14px;
  min-height: 30px;
  font-size: 12px;
  font-weight: 600;
  box-shadow: 0 3px 10px rgba(78, 121, 196, 0.22);
}}

.v15-lib-primary-btn:hover {{
  background-color: #3f67b0;
}}

.v15-lib-settings-input {{
  background-color: #f1f3f7;
  color: #202634;
  border: 1px solid #e2e6ee;
  border-radius: 8px;
  padding: 4px 9px;
  min-height: 28px;
  font-size: 12px;
}}

.v15-dark .v15-lib-settings-input {{
  background-color: #202531;
  color: #e9edf7;
  border-color: #303746;
}}

.v15-lib-settings-dd > button {{
  background-image: none;
  background-color: #f1f3f7;
  color: #202634;
  border: 1px solid #e2e6ee;
  border-radius: 8px;
  padding: 4px 10px;
  min-height: 28px;
  font-size: 12px;
  box-shadow: none;
}}

.v15-dark .v15-lib-settings-dd > button {{
  background-color: #202531;
  color: #e9edf7;
  border-color: #303746;
}}

.v15-lib-chip {{
  background-color: #f1f3f7;
  color: #202634;
  border: 1px solid #e2e6ee;
  border-radius: 7px;
  padding: 2px 8px;
  font-size: 11px;
}}

.v15-dark .v15-lib-chip {{
  background-color: #202531;
  color: #e9edf7;
  border-color: #303746;
}}

.v15-lib-chip-btn {{
  background: transparent;
  border: none;
  box-shadow: none;
  min-width: 16px;
  min-height: 16px;
  padding: 0 2px;
  color: #7a8190;
}}

.v15-lib-chip-btn:hover {{
  color: #b34759;
}}

.v15-lib-keycap {{
  font-family: {V15Tokens.PlatformGNOME.MONO_FONT_FAMILY};
  font-size: 10.5px;
  padding: 2px 6px;
  border-radius: 5px;
  border: 1px solid #e2e6ee;
  color: #7a8190;
  background: transparent;
}}

.v15-dark .v15-lib-keycap {{
  border-color: #303746;
  color: #8d98aa;
}}

window.v15-lib-window scrolledwindow scrollbar slider {{
  min-width: 5px;
  min-height: 5px;
  border-radius: 99px;
  background-color: rgba(130, 146, 174, 0.30);
}}

window.v15-lib-window scrolledwindow scrollbar slider:hover {{
  background-color: rgba(130, 146, 174, 0.50);
}}
"""


class V15LibCssProvider:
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
        provider.load_from_data(_V15_LIB_CSS.encode("utf-8"))
        Gtk.StyleContext.add_provider_for_display(
            display,
            provider,
            Gtk.STYLE_PROVIDER_PRIORITY_APPLICATION + 1,
        )
        cls._provider = provider
        cls._installed = True
