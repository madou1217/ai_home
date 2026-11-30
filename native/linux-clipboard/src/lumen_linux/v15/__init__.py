"""Paste Lumen V15 — Strict Native Linux GTK4/Adwaita UI package.

Phase L1 (Orbit):
- Exact V15 + GNOME platform tokens (`tokens.py`)
- Single-source-of-truth semantic identity & source attribution (`identity.py`)
- Pure GSK vector glyph catalog (`glyphs.py`)
- Optical glass/glow materials & floating toast (`materials.py`)
- Optical Dots 3.0 vertical 5-point sliding navigator (`optical_dots.py`)
- Two-phase soft dissolution & 900ms capture particle engine (`orbit_particles.py`)
- Shared-lift Orbit card, 28/22/13 close button & rail viewport (`orbit_rail.py`)
- Multi-screen bottom-row topology, layer-shell/X11 & honest Wayland degradation (`platform_orbit.py`)
- Single logical multi-display Orbit controller (`orbit_controller.py`)

Phase L2 (App Management Window):
- GNOME/V15 Library tokens, prefs, vector glyphs, controls & scoped CSS (`library_tokens.py`)
- 192px Sidebar with luminous brand mark & 39px nav buttons (`library_sidebar.py`)
- App-Top clamp Search, 52px List rows, Gallery cards & Batch Bar (`library_history.py`)
- Cardless Inspector (`clamp(330, 48%, 620)`) with inline text edit & copy feedback (`library_inspector.py`)
- Grouped Advanced Settings view (`library_settings.py`)
- 3-pane `V15LibraryWindow` with real `Gtk.HeaderBar` & 380ms collapse (`library_window.py`)

Phase L3 (Quick Look Peek Modal):
- Strict 640px floating peek modal (`V15QuickLookWindow`) with `19px` card radius,
  `var(--surface)` (`#f9fafc`/`#171b25`), `20px/-0.04em` `h2` + `‹ n / m ›` pager,
  `var(--base)` content well (`135..420px`) reusing `preview_renderers` + ZIP/Folder/CSV,
  and `43px` status/action footer (`quicklook_window.py`)
"""

from .glyphs import V15GlyphWidget, V15Glyphs
from .identity import (
    ALL_LOGICAL_CATEGORIES,
    ContentFamily,
    ContentIdentity,
    LogicalCategory,
    V15ContentIdentityRegistry,
    V15SourceAttribution,
)
from .library_history import V15LibraryAppTopView, V15LibraryBatchBarView, V15LibraryHistoryView, V15LibrarySearchBox
from .library_inspector import V15LibraryInspectorView
from .library_settings import V15LibrarySettingsView
from .library_sidebar import V15LibrarySidebarView
from .library_tokens import (
    V15LibCssProvider,
    V15LibGlyphs,
    V15LibIconButton,
    V15LibPalette,
    V15LibTokens,
    V15LibToggleSwitch,
    V15LibraryNavSection,
    V15LibraryPrefs,
    V15LibrarySortMode,
    V15LibraryViewMode,
)
from .library_window import V15LibraryWindow
from .materials import V15CardSurfaceWidget, V15OrbitBackdropWidget, V15ToastBannerWidget
from .optical_dots import V15OpticalDotBubbleWidget, V15OpticalDotsWidget
from .orbit_controller import V15OrbitController, V15OrbitViewport
from .orbit_particles import (
    V15CardSnapshot,
    V15OrbitAmbientParticlesWidget,
    V15OrbitParticleEngine,
    V15OrbitParticlesOverlayWidget,
    V15Rect,
)
from .orbit_rail import V15OrbitCardItem, V15OrbitCloseButton, V15OrbitRailViewport
from .platform_orbit import (
    V15LinuxDisplayTopology,
    V15LinuxPlatformOrbitHelper,
    V15LinuxViewportDescriptor,
    V15MonitorGeometry,
    V15PlatformCapabilityReport,
)
from .quicklook_window import (
    V15QuickLookCssProvider,
    V15QuickLookPalette,
    V15QuickLookSource,
    V15QuickLookTokens,
    V15QuickLookWindow,
)
from .tokens import ColorRGBA, V15Color, V15CssProvider, V15CubicBezier, V15Motion, V15Tokens

__all__ = [
    "ALL_LOGICAL_CATEGORIES",
    "ColorRGBA",
    "ContentFamily",
    "ContentIdentity",
    "LogicalCategory",
    "V15CardSnapshot",
    "V15CardSurfaceWidget",
    "V15Color",
    "V15ContentIdentityRegistry",
    "V15CssProvider",
    "V15CubicBezier",
    "V15GlyphWidget",
    "V15Glyphs",
    "V15LibCssProvider",
    "V15LibGlyphs",
    "V15LibIconButton",
    "V15LibPalette",
    "V15LibToggleSwitch",
    "V15LibTokens",
    "V15LibraryAppTopView",
    "V15LibraryBatchBarView",
    "V15LibraryHistoryView",
    "V15LibraryInspectorView",
    "V15LibraryNavSection",
    "V15LibraryPrefs",
    "V15LibrarySearchBox",
    "V15LibrarySettingsView",
    "V15LibrarySidebarView",
    "V15LibrarySortMode",
    "V15LibraryViewMode",
    "V15LibraryWindow",
    "V15LinuxDisplayTopology",
    "V15LinuxPlatformOrbitHelper",
    "V15LinuxViewportDescriptor",
    "V15MonitorGeometry",
    "V15Motion",
    "V15OpticalDotBubbleWidget",
    "V15OpticalDotsWidget",
    "V15OrbitAmbientParticlesWidget",
    "V15OrbitBackdropWidget",
    "V15OrbitCardItem",
    "V15OrbitCloseButton",
    "V15OrbitController",
    "V15OrbitParticleEngine",
    "V15OrbitParticlesOverlayWidget",
    "V15OrbitRailViewport",
    "V15OrbitViewport",
    "V15PlatformCapabilityReport",
    "V15QuickLookCssProvider",
    "V15QuickLookPalette",
    "V15QuickLookSource",
    "V15QuickLookTokens",
    "V15QuickLookWindow",
    "V15Rect",
    "V15SourceAttribution",
    "V15ToastBannerWidget",
    "V15Tokens",
]
