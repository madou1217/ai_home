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
    "V15Rect",
    "V15SourceAttribution",
    "V15ToastBannerWidget",
    "V15Tokens",
]
