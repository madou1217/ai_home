"""V15 Orbit rail viewport, card item, close affordance (28/22/13), and time-yield header.

Implements README-Lumen-V15.md §3, §17.1, §18.2, §18.3, §19.1, A24, A38, A48, A68–A69:
- Single shared optical lift container (`0 / -2 / -5 / -7` DIP, `320ms cubic-bezier(.2,.9,.25,1.2)`)
  moving card surface, header, and sibling 28×28 close button atomically via `Gsk.Transform`.
- Close button: 28×28 hit box (`top: 4, right: 7`), 22×22 circular optical surface (`inset: 3`),
  13×13 rounded-cap X (`1.9` grid stroke), reveal scale `240ms` (delay `85ms`), reveal opacity
  `100ms` (delay `145ms`), hover scale `1.08` + 90deg X rotation + warm rose fill, press `0.88`,
  focus-visible `#6c9eff` 2px ring, strictly isolated from card paste & rail drag.
- Header (`height: 34` inside 1px border -> center y=18 == close center 4+14): time yields from
  right padding `12 -> 43` (`210ms`, leave delay `100ms`), never hidden or truncated.
- Content-first V14/V15 card bodies for text, syntax-highlighted code, color swatch, image,
  link, document/PDF, audio/video/musicgroup cover fan, file collections, and archives.
"""

from __future__ import annotations

import math
import os
import re
import threading
from typing import Callable, Optional
from urllib.parse import urlparse

from gi.repository import Graphene, Gsk, Pango

from ..api import ClipboardStore
from ..capabilities import Gdk, GLib, Gtk
from ..models import ClipboardItem, decode_data_url_texture, texture_from_bytes
from ..preview_registry import BoundedPreviewCache
from ..preview_renderers.pdf_renderer import (
    PdfThumbnailPayload,
    has_pdf_thumbnail_backend,
    render_pdf_first_page_payload_from_bytes,
    render_pdf_first_page_payload_from_file,
)
from .glyphs import V15Glyphs, V15GlyphWidget
from .identity import ContentFamily, ContentIdentity, LogicalCategory, V15ContentIdentityRegistry, V15SourceAttribution
from .materials import (
    V15CardSurfaceWidget,
    append_rounded_border,
    append_rounded_shadow,
    css_gradient_points,
    make_rounded_rect,
)
from .orbit_particles import V15CardSnapshot, capture_widget_snapshot
from .tokens import ColorRGBA, V15Color, V15Motion, V15Tokens, make_gsk_stop


# ---------------------------------------------------------------------------
# Async PDF Page-1 Thumbnail Coordinator (Poppler GI / pdftoppm; Zero Fake Previews)
# ---------------------------------------------------------------------------

_PDF_THUMB_MAX_SIZE: int = 260
_PDF_THUMB_MAX_REMOTE_BYTES: int = 24 * 1024 * 1024
_PDF_THUMB_FAILED_LIMIT: int = 256
_PDF_THUMB_FAILED: set[str] = set()
_PDF_THUMB_PENDING: dict[str, list[Callable[[Optional[Gdk.Texture]], None]]] = {}


def _request_pdf_first_page_thumbnail(
    item: ClipboardItem,
    on_ready: Callable[[Optional[Gdk.Texture]], None],
) -> None:
    """Fetches/renders a real page-1 PDF thumbnail asynchronously with request deduplication."""
    thumb_key = f"v15pdfthumb:{item.id}:{item.sha256 or item.primary_file_path or ''}"
    cache = BoundedPreviewCache.shared()
    cached = cache.image(thumb_key)
    if cached is not None:
        on_ready(cached)
        return
    if thumb_key in _PDF_THUMB_FAILED or not has_pdf_thumbnail_backend():
        on_ready(None)
        return
    if thumb_key in _PDF_THUMB_PENDING:
        _PDF_THUMB_PENDING[thumb_key].append(on_ready)
        return
    _PDF_THUMB_PENDING[thumb_key] = [on_ready]

    def _deliver_on_main(payload: Optional[PdfThumbnailPayload]) -> bool:
        tex = payload.to_texture() if payload is not None else None
        if tex is not None:
            cache.store_image(thumb_key, tex)
        else:
            if len(_PDF_THUMB_FAILED) >= _PDF_THUMB_FAILED_LIMIT:
                _PDF_THUMB_FAILED.clear()
            _PDF_THUMB_FAILED.add(thumb_key)
        callbacks = _PDF_THUMB_PENDING.pop(thumb_key, [])
        for cb in callbacks:
            try:
                cb(tex)
            except Exception:
                pass
        return False

    local_path = item.primary_file_path
    if local_path and os.path.isfile(local_path):
        def _local_worker() -> None:
            payload = render_pdf_first_page_payload_from_file(local_path, max_size=_PDF_THUMB_MAX_SIZE)
            GLib.idle_add(_deliver_on_main, payload, priority=GLib.PRIORITY_DEFAULT)

        threading.Thread(target=_local_worker, name="lumen-v15-orbit-pdf-thumb", daemon=True).start()
        return

    if item.kind == "file" and item.materialized and (item.byte_size <= 0 or item.byte_size <= _PDF_THUMB_MAX_REMOTE_BYTES):
        def _on_bytes(res: tuple[bytes, str]) -> None:
            raw_pdf = res[0]

            def _bytes_worker() -> None:
                payload = render_pdf_first_page_payload_from_bytes(raw_pdf, max_size=_PDF_THUMB_MAX_SIZE)
                GLib.idle_add(_deliver_on_main, payload, priority=GLib.PRIORITY_DEFAULT)

            threading.Thread(target=_bytes_worker, name="lumen-v15-orbit-pdf-bytes", daemon=True).start()

        def _on_err(_exc: Exception) -> None:
            _deliver_on_main(None)

        ClipboardStore.shared().api.fetch_item_file_data(
            item.id,
            index=0,
            on_success=_on_bytes,
            on_error=_on_err,
        )
        return

    _deliver_on_main(None)


# ---------------------------------------------------------------------------
# Async Code-File Snippet Coordinator (Bounded UTF-8 Read; Non-Blocking)
# ---------------------------------------------------------------------------

_CODE_SNIPPET_MAX_LOCAL_BYTES: int = 2 * 1024 * 1024
_CODE_SNIPPET_MAX_REMOTE_BYTES: int = 512 * 1024
_CODE_SNIPPET_READ_BYTES: int = 4096
_CODE_SNIPPET_CACHE_LIMIT: int = 64
_CODE_SNIPPET_CACHE: dict[str, str] = {}
_CODE_SNIPPET_FAILED: set[str] = set()
_CODE_SNIPPET_PENDING: dict[str, list[Callable[[Optional[str]], None]]] = {}


def _decode_bounded_text_snippet(raw: bytes) -> Optional[str]:
    if not raw:
        return None
    chunk = raw[:_CODE_SNIPPET_READ_BYTES]
    if b"\x00" in chunk:
        return None
    text = chunk.decode("utf-8", errors="replace").lstrip("\ufeff")
    return text if text.strip() else None


def _read_bounded_local_snippet(path: str) -> Optional[str]:
    try:
        st = os.stat(path)
        if st.st_size <= 0 or st.st_size > _CODE_SNIPPET_MAX_LOCAL_BYTES:
            return None
        with open(path, "rb") as fh:
            data = fh.read(_CODE_SNIPPET_READ_BYTES)
        return _decode_bounded_text_snippet(data)
    except Exception:
        return None


def _request_code_file_snippet(
    item: ClipboardItem,
    on_ready: Callable[[Optional[str]], None],
) -> None:
    """Loads a bounded UTF-8 head snippet for code-file items asynchronously."""
    local_path = (item.primary_file_path or "").strip()
    cache_key = f"v15code:{item.id}:{item.sha256}:{local_path}"
    cached = _CODE_SNIPPET_CACHE.get(cache_key)
    if cached is not None:
        on_ready(cached)
        return
    if cache_key in _CODE_SNIPPET_FAILED:
        on_ready(None)
        return
    if cache_key in _CODE_SNIPPET_PENDING:
        _CODE_SNIPPET_PENDING[cache_key].append(on_ready)
        return
    _CODE_SNIPPET_PENDING[cache_key] = [on_ready]

    def _deliver_on_main(snippet: Optional[str]) -> bool:
        if snippet:
            if len(_CODE_SNIPPET_CACHE) >= _CODE_SNIPPET_CACHE_LIMIT:
                _CODE_SNIPPET_CACHE.clear()
            _CODE_SNIPPET_CACHE[cache_key] = snippet
        else:
            if len(_CODE_SNIPPET_FAILED) >= _PDF_THUMB_FAILED_LIMIT:
                _CODE_SNIPPET_FAILED.clear()
            _CODE_SNIPPET_FAILED.add(cache_key)
        callbacks = _CODE_SNIPPET_PENDING.pop(cache_key, [])
        for cb in callbacks:
            try:
                cb(snippet)
            except Exception:
                pass
        return False

    if local_path and os.path.isfile(local_path):
        def _local_worker() -> None:
            snippet = _read_bounded_local_snippet(local_path)
            GLib.idle_add(_deliver_on_main, snippet, priority=GLib.PRIORITY_DEFAULT)

        threading.Thread(target=_local_worker, name="lumen-v15-orbit-code-snippet", daemon=True).start()
        return

    if item.kind == "file" and item.materialized and 0 < item.byte_size <= _CODE_SNIPPET_MAX_REMOTE_BYTES:
        def _on_bytes(res: tuple[bytes, str]) -> None:
            snippet = _decode_bounded_text_snippet(res[0])
            _deliver_on_main(snippet)

        def _on_err(_exc: Exception) -> None:
            _deliver_on_main(None)

        ClipboardStore.shared().api.fetch_item_file_data(
            item.id,
            index=0,
            on_success=_on_bytes,
            on_error=_on_err,
        )
        return

    _deliver_on_main(None)


# ---------------------------------------------------------------------------
# V15 Orbit Close Affordance (28×28 hit / 22×22 optical circle / 13×13 X)
# ---------------------------------------------------------------------------


class V15OrbitCloseButton(Gtk.Widget):
    """Independent 28×28 circular remove-history affordance (`README-Lumen-V15.md` §19.1)."""

    def __init__(
        self,
        on_activate: Optional[Callable[[], None]] = None,
        on_pointer_hover_changed: Optional[Callable[[bool], None]] = None,
    ) -> None:
        super().__init__()
        hit = int(V15Tokens.Close.HIT_SIZE)
        self.set_size_request(hit, hit)
        self.set_overflow(Gtk.Overflow.VISIBLE)
        self.set_can_target(False)
        self.set_focusable(False)
        self.set_tooltip_text("移除记录 (Delete)")
        self.set_accessible_role(Gtk.AccessibleRole.BUTTON)
        self.update_property([Gtk.AccessibleProperty.DESCRIPTION], ["移除此条剪贴板历史记录，不删除原文件"])

        self.on_activate = on_activate
        self.on_pointer_hover_changed = on_pointer_hover_changed

        self._is_dark = False
        self._is_revealed = False
        self._is_hovered = False
        self._is_pressed = False
        self._is_keyboard_focused = False
        self._is_suppressed = False

        # Animated scalars
        self._opacity = 0.0
        self._opacity_from = 0.0
        self._opacity_to = 0.0
        self._opacity_start_us = 0
        self._opacity_dur_us = 0

        self._scale = V15Tokens.Close.HIDDEN_SCALE
        self._scale_from = V15Tokens.Close.HIDDEN_SCALE
        self._scale_to = V15Tokens.Close.HIDDEN_SCALE
        self._scale_start_us = 0
        self._scale_dur_us = 0

        self._hover_t = 0.0
        self._hover_from = 0.0
        self._hover_to = 0.0
        self._hover_start_us = 0
        self._hover_dur_us = 0

        self._glyph_t = 0.0
        self._glyph_from = 0.0
        self._glyph_to = 0.0
        self._glyph_start_us = 0
        self._glyph_dur_us = 0

        self._tick_id = 0
        self._install_controllers()

    def _install_controllers(self) -> None:
        motion = Gtk.EventControllerMotion.new()
        motion.connect("enter", self._on_enter)
        motion.connect("leave", self._on_leave)
        self.add_controller(motion)

        click = Gtk.GestureClick.new()
        click.set_button(1)
        click.set_propagation_phase(Gtk.PropagationPhase.CAPTURE)
        click.connect("pressed", self._on_pressed)
        click.connect("released", self._on_released)
        click.connect("stopped", self._on_stopped)
        self.add_controller(click)

    def do_dispose(self) -> None:
        self._stop_tick()
        Gtk.Widget.do_dispose(self)

    def do_unmap(self) -> None:
        self._stop_tick()
        Gtk.Widget.do_unmap(self)

    def configure_accessibility(self, item_title: str) -> None:
        self.update_property([Gtk.AccessibleProperty.LABEL], [f"移除 {item_title}"])

    def apply_appearance(self, is_dark: bool) -> None:
        self._is_dark = bool(is_dark)
        self.queue_draw()

    def set_suppressed(self, suppressed: bool) -> None:
        self._is_suppressed = bool(suppressed)
        if self._is_suppressed:
            self._is_revealed = False
            self._is_hovered = False
            self._is_pressed = False
            self._opacity = self._opacity_from = self._opacity_to = 0.0
            self._scale = self._scale_from = self._scale_to = V15Tokens.Close.HIDDEN_SCALE
            self._hover_t = self._hover_from = self._hover_to = 0.0
            self._glyph_t = self._glyph_from = self._glyph_to = 0.0
            self._opacity_dur_us = self._scale_dur_us = self._hover_dur_us = self._glyph_dur_us = 0
            self.set_can_target(False)
            self._stop_tick()
            self.queue_draw()

    def set_keyboard_focused(self, focused: bool) -> None:
        focused = bool(focused)
        if self._is_keyboard_focused != focused:
            self._is_keyboard_focused = focused
            self.queue_draw()

    def set_revealed(self, revealed: bool, animated: bool = True) -> None:
        if self._is_suppressed:
            return
        effective = bool(revealed or self._is_keyboard_focused)
        if effective == self._is_revealed:
            return
        self._is_revealed = effective
        self.set_can_target(effective)
        if not effective:
            self._is_hovered = False
            self._is_pressed = False

        c = V15Tokens.Close
        target_scale = self._current_visible_scale() if effective else c.HIDDEN_SCALE
        target_op = 1.0 if effective else 0.0
        use_anim = animated and V15Motion.is_enabled() and self.get_mapped()

        if not use_anim:
            self._opacity = self._opacity_from = self._opacity_to = target_op
            self._scale = self._scale_from = self._scale_to = target_scale
            self._opacity_dur_us = 0
            self._scale_dur_us = 0
            if not effective:
                self._hover_t = self._hover_from = self._hover_to = 0.0
                self._glyph_t = self._glyph_from = self._glyph_to = 0.0
                self._hover_dur_us = self._glyph_dur_us = 0
            self._stop_tick()
            self.queue_draw()
            return

        now = GLib.get_monotonic_time()
        # Reveal delays: scale 85ms (240ms dur), opacity 145ms (100ms dur). Leave: 0ms delay.
        scale_delay_us = int(round(c.REVEAL_SCALE_DELAY * 1_000_000)) if effective else 0
        op_delay_us = int(round(c.REVEAL_OPACITY_DELAY * 1_000_000)) if effective else 0

        self._scale_from = self._scale
        self._scale_to = target_scale
        self._scale_start_us = now + scale_delay_us
        self._scale_dur_us = int(round(c.SCALE_DURATION * 1_000_000))

        self._opacity_from = self._opacity
        self._opacity_to = target_op
        self._opacity_start_us = now + op_delay_us
        self._opacity_dur_us = int(round(c.OPACITY_DURATION * 1_000_000))

        if not effective:
            self._animate_interactive(animated=True)
        else:
            self._ensure_tick()
            self.queue_draw()

    def _current_visible_scale(self) -> float:
        c = V15Tokens.Close
        if self._is_pressed:
            return c.PRESS_SCALE
        if self._is_hovered:
            return c.HOVER_SCALE
        return c.REVEALED_SCALE

    def _animate_interactive(self, animated: bool) -> None:
        c = V15Tokens.Close
        use_anim = animated and V15Motion.is_enabled() and self.get_mapped()
        target_hover = 1.0 if self._is_hovered else 0.0
        target_scale = self._current_visible_scale() if self._is_revealed else c.HIDDEN_SCALE

        if not use_anim:
            self._scale = self._scale_from = self._scale_to = target_scale
            self._hover_t = self._hover_from = self._hover_to = target_hover
            self._glyph_t = self._glyph_from = self._glyph_to = target_hover
            self._scale_dur_us = self._hover_dur_us = self._glyph_dur_us = 0
            self.queue_draw()
            return

        now = GLib.get_monotonic_time()
        self._scale_from = self._scale
        self._scale_to = target_scale
        self._scale_start_us = now
        self._scale_dur_us = int(round((0.14 if self._is_pressed else c.SCALE_DURATION) * 1_000_000))

        self._hover_from = self._hover_t
        self._hover_to = target_hover
        self._hover_start_us = now
        self._hover_dur_us = int(round(c.SURFACE_COLOR_DURATION * 1_000_000))

        self._glyph_from = self._glyph_t
        self._glyph_to = target_hover
        self._glyph_start_us = now
        self._glyph_dur_us = int(round(c.GLYPH_HOVER_DURATION * 1_000_000))

        self._ensure_tick()
        self.queue_draw()

    def _on_enter(self, _ctrl: Gtk.EventControllerMotion, _x: float, _y: float) -> None:
        if not self._is_revealed or self._is_suppressed:
            return
        self._is_hovered = True
        self._animate_interactive(animated=True)
        if self.on_pointer_hover_changed is not None:
            self.on_pointer_hover_changed(True)

    def _on_leave(self, _ctrl: Gtk.EventControllerMotion) -> None:
        if self._is_hovered:
            self._is_hovered = False
            self._animate_interactive(animated=True)
            if self.on_pointer_hover_changed is not None:
                self.on_pointer_hover_changed(False)

    def _on_pressed(self, gesture: Gtk.GestureClick, _n: int, _x: float, _y: float) -> None:
        if not self._is_revealed or self._is_suppressed:
            return
        gesture.set_state(Gtk.EventSequenceState.CLAIMED)
        self._is_pressed = True
        self._animate_interactive(animated=True)

    def _on_released(self, gesture: Gtk.GestureClick, _n: int, x: float, y: float) -> None:
        was_pressed = self._is_pressed
        self._is_pressed = False
        self._animate_interactive(animated=True)
        if not (was_pressed and self._is_revealed and not self._is_suppressed):
            return
        gesture.set_state(Gtk.EventSequenceState.CLAIMED)
        w = float(self.get_width())
        h = float(self.get_height())
        if -4.0 <= x <= w + 4.0 and -4.0 <= y <= h + 4.0:
            self._is_suppressed = True
            self.set_can_target(False)
            if self.on_activate is not None:
                self.on_activate()

    def _on_stopped(self, _gesture: Gtk.GestureClick) -> None:
        if self._is_pressed:
            self._is_pressed = False
            self._animate_interactive(animated=True)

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
        c = V15Tokens.Close
        still = False

        if self._opacity_dur_us > 0:
            if now < self._opacity_start_us:
                still = True
            else:
                raw = max(0.0, min(1.0, (now - self._opacity_start_us) / float(self._opacity_dur_us)))
                self._opacity = self._opacity_from + (self._opacity_to - self._opacity_from) * raw
                if raw >= 1.0:
                    self._opacity = self._opacity_to
                    self._opacity_dur_us = 0
                else:
                    still = True

        if self._scale_dur_us > 0:
            if now < self._scale_start_us:
                still = True
            else:
                raw = max(0.0, min(1.0, (now - self._scale_start_us) / float(self._scale_dur_us)))
                eased = c.SCALE_CURVE.evaluate(raw)
                self._scale = self._scale_from + (self._scale_to - self._scale_from) * eased
                if raw >= 1.0:
                    self._scale = self._scale_to
                    self._scale_dur_us = 0
                else:
                    still = True

        if self._hover_dur_us > 0:
            raw = max(0.0, min(1.0, (now - self._hover_start_us) / float(self._hover_dur_us)))
            self._hover_t = self._hover_from + (self._hover_to - self._hover_from) * raw
            if raw >= 1.0:
                self._hover_t = self._hover_to
                self._hover_dur_us = 0
            else:
                still = True

        if self._glyph_dur_us > 0:
            raw = max(0.0, min(1.0, (now - self._glyph_start_us) / float(self._glyph_dur_us)))
            eased = c.GLYPH_HOVER_CURVE.evaluate(raw)
            self._glyph_t = self._glyph_from + (self._glyph_to - self._glyph_from) * eased
            if raw >= 1.0:
                self._glyph_t = self._glyph_to
                self._glyph_dur_us = 0
            else:
                still = True

        self.queue_draw()
        if not still:
            self._tick_id = 0
            return False
        return True

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        if self._opacity <= 0.005:
            return
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 4.0 or h < 4.0:
            return

        c = V15Tokens.Close
        cx = w * 0.5
        cy = h * 0.5
        inset = c.SURFACE_INSET
        circ_x = inset
        circ_y = inset
        circ_s = c.SURFACE_SIZE
        circ_r = circ_s * 0.5

        snapshot.push_opacity(max(0.0, min(1.0, self._opacity)))
        snapshot.save()
        snapshot.translate(Graphene.Point().init(cx, cy))
        snapshot.scale(self._scale, self._scale)
        snapshot.translate(Graphene.Point().init(-cx, -cy))

        # Focus-visible ring (`2px solid #6c9eff; outline-offset: 1px`)
        if self._is_keyboard_focused:
            ring_pad = c.FOCUS_RING_OFFSET + c.FOCUS_RING_WIDTH * 0.5
            rw = w + ring_pad * 2.0
            rh = h + ring_pad * 2.0
            append_rounded_border(
                snapshot,
                -ring_pad,
                -ring_pad,
                rw,
                rh,
                rw * 0.5,
                c.FOCUS_RING_WIDTH,
                c.FOCUS_RING_COLOR,
            )

        # 22×22 optical circle shadow
        if self._is_dark:
            shadow = c.DARK_SURFACE_SHADOW
        else:
            shadow = c.LIGHT_HOVER_SHADOW if self._hover_t > 0.5 else c.LIGHT_SURFACE_SHADOW
        append_rounded_shadow(snapshot, circ_x, circ_y, circ_s, circ_s, circ_r, shadow)

        # 22×22 optical circle gradient + hover tint blend
        rr = make_rounded_rect(circ_x, circ_y, circ_s, circ_s, circ_r)
        circ_rect = Graphene.Rect().init(circ_x, circ_y, circ_s, circ_s)
        snapshot.push_rounded_clip(rr)
        p0, p1 = css_gradient_points(c.SURFACE_GRADIENT_DEGREES, circ_s, circ_s)
        sp0 = Graphene.Point().init(circ_x + p0.x, circ_y + p0.y)
        sp1 = Graphene.Point().init(circ_x + p1.x, circ_y + p1.y)
        if self._is_dark:
            snapshot.append_linear_gradient(
                circ_rect, sp0, sp1,
                [make_gsk_stop(0.0, c.DARK_SURFACE_START), make_gsk_stop(1.0, c.DARK_SURFACE_END)],
            )
            if self._hover_t > 0.004:
                snapshot.append_color(c.DARK_HOVER_SURFACE_FILL.scaled_alpha(self._hover_t).to_gdk(), circ_rect)
        else:
            snapshot.append_linear_gradient(
                circ_rect, sp0, sp1,
                [make_gsk_stop(0.0, c.LIGHT_SURFACE_START), make_gsk_stop(1.0, c.LIGHT_SURFACE_END)],
            )
            if self._hover_t > 0.004:
                snapshot.append_color(c.LIGHT_HOVER_SURFACE_FILL.scaled_alpha(self._hover_t).to_gdk(), circ_rect)
        snapshot.pop()

        # Inner 0.6px crisp circle border
        if self._is_dark:
            b_col = c.DARK_INNER_BORDER_COLOR
        else:
            b_col = V15Color.mix(c.LIGHT_INNER_BORDER_COLOR, c.LIGHT_HOVER_BORDER_COLOR, self._hover_t)
        append_rounded_border(snapshot, circ_x, circ_y, circ_s, circ_s, circ_r, c.LIGHT_INNER_BORDER_WIDTH, b_col)

        # 13×13 vector X with smooth 90deg rotation + 0.95 scale on hover
        if self._is_dark:
            glyph_col = V15Color.mix(c.DARK_GLYPH_COLOR, c.DARK_HOVER_GLYPH_COLOR, self._hover_t)
        else:
            glyph_col = V15Color.mix(c.LIGHT_GLYPH_COLOR, c.LIGHT_HOVER_GLYPH_COLOR, self._hover_t)

        g_size = c.GLYPH_SIZE
        rot_deg = c.HOVER_GLYPH_ROTATION_DEG * self._glyph_t
        g_scale = 1.0 + (c.HOVER_GLYPH_SCALE - 1.0) * self._glyph_t

        snapshot.save()
        snapshot.translate(Graphene.Point().init(cx, cy))
        if abs(rot_deg) > 0.01:
            snapshot.rotate(rot_deg)
        if abs(g_scale - 1.0) > 0.001:
            snapshot.scale(g_scale, g_scale)
        snapshot.translate(Graphene.Point().init(-g_size * 0.5, -g_size * 0.5))
        V15Glyphs.append_action(snapshot, "close_x", size=g_size, color=glyph_col)
        snapshot.restore()

        snapshot.restore()
        snapshot.pop()


# ---------------------------------------------------------------------------
# Language-Aware Mini Code Box Highlighter (Pango Markup, §18.2 / A60)
# ---------------------------------------------------------------------------

_KW_SETS: dict[str, frozenset[str]] = {
    "js": frozenset({"async", "await", "function", "const", "let", "var", "return", "if", "else", "for", "while", "import", "export", "from", "default", "class", "new", "try", "catch", "finally", "throw", "switch", "case", "break", "continue", "true", "false", "null", "undefined"}),
    "jsx": frozenset({"async", "await", "function", "const", "let", "var", "return", "if", "else", "for", "while", "import", "export", "from", "default", "class", "new", "try", "catch", "true", "false", "null", "undefined"}),
    "ts": frozenset({"async", "await", "function", "const", "let", "var", "return", "if", "else", "for", "while", "interface", "type", "enum", "export", "import", "from", "default", "class", "extends", "implements", "public", "private", "protected", "readonly", "string", "number", "boolean", "void", "true", "false", "null", "undefined"}),
    "tsx": frozenset({"async", "await", "function", "const", "let", "var", "return", "if", "else", "interface", "type", "enum", "export", "import", "from", "class", "public", "private", "readonly", "string", "number", "boolean", "void", "true", "false", "null"}),
    "go": frozenset({"package", "import", "func", "type", "struct", "interface", "return", "if", "else", "for", "range", "go", "defer", "chan", "select", "switch", "case", "default", "var", "const", "map", "nil", "true", "false", "error"}),
    "py": frozenset({"def", "async", "await", "class", "import", "from", "return", "if", "elif", "else", "for", "in", "while", "with", "as", "try", "except", "finally", "raise", "pass", "None", "True", "False", "lambda", "yield", "and", "or", "not"}),
    "rs": frozenset({"fn", "pub", "let", "mut", "struct", "enum", "impl", "trait", "use", "mod", "match", "if", "else", "for", "in", "while", "loop", "return", "async", "await", "where", "Self", "self", "true", "false", "Some", "None", "Ok", "Err"}),
    "cs": frozenset({"using", "namespace", "public", "private", "protected", "internal", "sealed", "partial", "static", "override", "readonly", "class", "struct", "record", "interface", "enum", "var", "return", "if", "else", "for", "foreach", "while", "async", "await", "new", "true", "false", "null", "void"}),
    "java": frozenset({"package", "import", "public", "private", "protected", "static", "final", "class", "interface", "enum", "extends", "implements", "return", "if", "else", "for", "while", "new", "try", "catch", "void", "true", "false", "null"}),
    "kt": frozenset({"package", "import", "fun", "val", "var", "data", "class", "object", "interface", "sealed", "return", "if", "else", "when", "for", "in", "while", "suspend", "true", "false", "null"}),
    "c": frozenset({"include", "define", "struct", "enum", "typedef", "const", "static", "extern", "void", "int", "char", "float", "double", "return", "if", "else", "for", "while", "switch", "case", "sizeof", "NULL"}),
    "cpp": frozenset({"include", "namespace", "using", "class", "struct", "enum", "template", "typename", "const", "constexpr", "auto", "static", "virtual", "override", "void", "int", "bool", "return", "if", "else", "for", "while", "nullptr", "true", "false"}),
    "swift": frozenset({"struct", "class", "enum", "protocol", "extension", "let", "var", "func", "return", "import", "if", "else", "guard", "for", "in", "switch", "case", "async", "await", "throws", "try", "public", "private", "final", "static", "true", "false", "nil"}),
    "php": frozenset({"function", "class", "interface", "trait", "public", "private", "protected", "static", "final", "return", "if", "else", "elseif", "foreach", "for", "while", "as", "namespace", "use", "new", "echo", "try", "catch", "true", "false", "null"}),
    "rb": frozenset({"def", "end", "class", "module", "if", "elsif", "else", "unless", "do", "return", "require", "include", "true", "false", "nil"}),
    "sql": frozenset({"SELECT", "DISTINCT", "FROM", "WHERE", "INSERT", "INTO", "VALUES", "UPDATE", "SET", "DELETE", "CREATE", "ALTER", "DROP", "TABLE", "VIEW", "INDEX", "JOIN", "LEFT", "RIGHT", "INNER", "OUTER", "ON", "GROUP", "BY", "HAVING", "ORDER", "ASC", "DESC", "LIMIT", "OFFSET", "UNION", "WITH", "AS", "AND", "OR", "NOT", "IN", "IS", "LIKE", "CASE", "WHEN", "THEN", "ELSE", "END", "NULL", "TRUE", "FALSE"}),
    "sh": frozenset({"if", "then", "elif", "else", "fi", "for", "in", "do", "done", "while", "export", "local", "return", "set", "echo", "case", "esac", "function", "sudo", "exit"}),
    "zsh": frozenset({"if", "then", "elif", "else", "fi", "for", "in", "do", "done", "while", "export", "local", "return", "set", "echo", "case", "esac", "function"}),
    "fish": frozenset({"function", "end", "if", "else", "for", "in", "set", "return", "echo", "switch", "case"}),
    "css": frozenset({"display", "position", "transition", "transform", "background", "color", "border", "border-radius", "padding", "margin", "flex", "grid", "opacity", "width", "height", "font-size", "line-height", "overflow", "white-space"}),
    "docker": frozenset({"FROM", "AS", "RUN", "COPY", "ADD", "WORKDIR", "ENV", "ARG", "EXPOSE", "CMD", "ENTRYPOINT", "USER", "VOLUME", "LABEL"}),
    "graphql": frozenset({"query", "mutation", "subscription", "fragment", "on", "schema", "type", "interface", "input", "enum", "scalar", "union", "extend", "true", "false", "null"}),
    "yaml": frozenset({"true", "false", "null", "yes", "no"}),
    "toml": frozenset({"true", "false"}),
}

_HASH_COMMENT_LANGS: frozenset[str] = frozenset({
    "py", "sh", "zsh", "fish", "yaml", "rb", "toml", "ini", "docker", "make", "r", "pl", "ps1",
})
_DASH_COMMENT_LANGS: frozenset[str] = frozenset({"sql", "lua", "hs"})

_TOKEN_RE_SLASH = re.compile(
    r'(?P<comment>//[^\n]*)'
    r'|(?P<string>"(?:\\.|[^"\\])*"|\'(?:\\.|[^\'\\])*\'|`(?:\\.|[^`\\])*`)'
    r'|(?P<phpvar>\$[A-Za-z_]\w*)'
    r'|(?P<number>\b\d+(?:\.\d+)?\b)'
    r'|(?P<ident>\b[A-Za-z_]\w*\b)'
)
_TOKEN_RE_HASH = re.compile(
    r'(?P<comment>#[^\n]*)'
    r'|(?P<string>"(?:\\.|[^"\\])*"|\'(?:\\.|[^\'\\])*\')'
    r'|(?P<number>\b\d+(?:\.\d+)?\b)'
    r'|(?P<ident>\b[A-Za-z_]\w*\b)'
)
_TOKEN_RE_DASH = re.compile(
    r'(?P<comment>--[^\n]*)'
    r'|(?P<string>"(?:\\.|[^"\\])*"|\'(?:\\.|[^\'\\])*\')'
    r'|(?P<number>\b\d+(?:\.\d+)?\b)'
    r'|(?P<ident>\b[A-Za-z_]\w*\b)'
)
_JSON_TOKEN_RE = re.compile(
    r'(?P<key>"(?:\\.|[^"\\])*"(?=\s*:))'
    r'|(?P<string>"(?:\\.|[^"\\])*")'
    r'|(?P<kw>\b(?:true|false|null)\b)'
    r'|(?P<number>-?\b\d+(?:\.\d+)?(?:[eE][+-]?\d+)?\b)'
)
_MARKUP_TOKEN_RE = re.compile(
    r'(?P<comment><!--[\s\S]*?-->)'
    r'|(?P<tag></?[\w:-]+|/?>)'
    r'|(?P<string>"[^"\n]*"|\'[^\'\n]*\')'
    r'|(?P<attr>[\w:-]+(?=\s*=))'
)


def _normalize_code_snippet(raw: str, max_lines: Optional[int] = None) -> str:
    limit = V15Tokens.Body.CODE_MAX_LINES if max_lines is None else max_lines
    normalized = (raw or "").replace("\r\n", "\n").replace("\r", "\n").replace("\t", "  ")
    lines = normalized.split("\n")
    if limit > 0:
        lines = lines[:limit]
    return "\n".join(lines)


def _highlight_with_regex(
    snippet: str,
    pattern: re.Pattern[str],
    color_for_match: Callable[[re.Match[str]], Optional[str]],
) -> str:
    out: list[str] = []
    pos = 0
    for m in pattern.finditer(snippet):
        if m.start() > pos:
            out.append(GLib.markup_escape_text(snippet[pos : m.start()]))
        esc = GLib.markup_escape_text(m.group(0))
        color = color_for_match(m)
        if color:
            out.append(f'<span foreground="{color}">{esc}</span>')
        else:
            out.append(esc)
        pos = m.end()
    if pos < len(snippet):
        out.append(GLib.markup_escape_text(snippet[pos:]))
    return "".join(out)


def highlight_code_pango_markup(raw: str, language: str, *, max_lines: Optional[int] = None) -> str:
    """Produces safe Pango markup for Orbit dark code wells (never colors `unknown` as JS)."""
    snippet = _normalize_code_snippet(raw, max_lines=max_lines)
    lang = (language or "unknown").strip().lower()
    if lang in ("unknown", "csv", "md") or not snippet:
        return GLib.markup_escape_text(snippet)

    body = V15Tokens.Body
    kw_hex = (
        body.CODE_KEYWORD_GO.to_css()
        if lang == "go"
        else (body.CODE_KEYWORD_PY.to_css() if lang == "py" else body.CODE_KEYWORD.to_css())
    )
    str_hex = body.CODE_STRING.to_css()
    fn_hex = body.CODE_FUNCTION.to_css()
    com_hex = body.CODE_COMMENT.to_css()
    num_hex = body.CODE_NUMBER.to_css()
    php_hex = body.CODE_VARIABLE_PHP.to_css()

    if lang == "json":
        def _json_color(m: re.Match[str]) -> Optional[str]:
            k = m.lastgroup
            if k == "key":
                return fn_hex
            if k == "string":
                return str_hex
            if k == "kw":
                return kw_hex
            if k == "number":
                return num_hex
            return None

        return _highlight_with_regex(snippet, _JSON_TOKEN_RE, _json_color)

    if lang in ("html", "xml", "svg"):
        def _markup_color(m: re.Match[str]) -> Optional[str]:
            k = m.lastgroup
            if k == "comment":
                return com_hex
            if k == "tag":
                return kw_hex
            if k == "string":
                return str_hex
            if k == "attr":
                return fn_hex
            return None

        return _highlight_with_regex(snippet, _MARKUP_TOKEN_RE, _markup_color)

    kws = _KW_SETS.get(lang) or frozenset()
    case_insensitive_kw = lang in ("sql", "docker")
    token_re = (
        _TOKEN_RE_HASH
        if lang in _HASH_COMMENT_LANGS
        else (_TOKEN_RE_DASH if lang in _DASH_COMMENT_LANGS else _TOKEN_RE_SLASH)
    )

    def _code_color(m: re.Match[str]) -> Optional[str]:
        k = m.lastgroup
        if k == "comment":
            return com_hex
        if k == "string":
            return str_hex
        if k == "phpvar" and lang == "php":
            return php_hex
        if k == "number":
            return num_hex
        if k == "ident":
            tok = m.group(0)
            if kws and ((tok.upper() in kws) if case_insensitive_kw else (tok in kws)):
                return kw_hex
            end_pos = m.end()
            if end_pos < len(snippet) and snippet[end_pos] == "(":
                return fn_hex
        return None

    return _highlight_with_regex(snippet, token_re, _code_color)


class V15CodeWellWidget(Gtk.Widget):
    """Exact prototype `.v10card .v10code` dark code well rendered via GSK + Pango.

    Specs: background `#1f2b3e`, foreground `#cfdeef`, `10.5px` monospace (no ligatures),
    line-height `1.55` (`1.5-1.6`), radius `8`, padding `10`, `white-space: pre`,
    `overflow: hidden`, `flex: 1` (zero minimum size so long code never stretches card width).
    """

    def __init__(
        self,
        code: str = "",
        language: str = "unknown",
        *,
        max_lines: Optional[int] = None,
    ) -> None:
        super().__init__()
        self.set_hexpand(True)
        self.set_vexpand(True)
        self.set_can_target(False)
        self.set_overflow(Gtk.Overflow.HIDDEN)
        self._raw_code = ""
        self._language = "unknown"
        self._max_lines = max_lines
        self._markup = ""
        self._plain_fallback = ""
        self.set_code(code, language, max_lines=max_lines)

    def set_code(self, code: str, language: str, *, max_lines: Optional[int] = None) -> None:
        if max_lines is not None:
            self._max_lines = max_lines
        self._raw_code = code or ""
        self._language = (language or "unknown").strip().lower()
        self._plain_fallback = _normalize_code_snippet(self._raw_code, max_lines=self._max_lines)
        self._markup = highlight_code_pango_markup(
            self._raw_code,
            self._language,
            max_lines=self._max_lines,
        )
        self.queue_draw()

    def do_measure(self, _orientation: Gtk.Orientation, _for_size: int) -> tuple[int, int, int, int]:
        # `flex: 1; min-height: 0; min-width: 0; overflow: hidden`
        return (0, 0, -1, -1)

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 2.0 or h < 2.0:
            return

        body = V15Tokens.Body
        bg = body.CODE_BACKGROUND
        pad = float(body.CODE_PADDING)
        rr = make_rounded_rect(0.0, 0.0, w, h, body.CODE_CORNER_RADIUS)
        rect = Graphene.Rect().init(0.0, 0.0, w, h)

        snapshot.push_rounded_clip(rr)
        snapshot.append_color(bg.to_gdk(), rect)

        inner_w = max(0.0, w - pad * 2.0)
        inner_h = max(0.0, h - pad * 2.0)
        if inner_w > 2.0 and inner_h > 2.0 and self._plain_fallback:
            layout = Pango.Layout.new(self.get_pango_context())
            desc = Pango.FontDescription.from_string(f"Monospace {body.CODE_FONT_SIZE:.1f}px")
            desc.set_absolute_size(int(round(body.CODE_FONT_SIZE * Pango.SCALE)))
            layout.set_font_description(desc)
            # Strict `white-space: pre` (no soft line wrapping)
            layout.set_width(-1)
            try:
                layout.set_markup(self._markup, -1)
            except Exception:
                layout.set_text(self._plain_fallback, -1)

            try:
                existing_attrs = layout.get_attributes()
                attrs = existing_attrs.copy() if existing_attrs is not None else Pango.AttrList.new()
                line_height_fn = getattr(Pango, "attr_line_height_new", None)
                if callable(line_height_fn):
                    attrs.insert(line_height_fn(float(body.CODE_LINE_HEIGHT)))
                else:
                    extra_px = body.CODE_FONT_SIZE * max(0.0, float(body.CODE_LINE_HEIGHT) - 1.0)
                    layout.set_spacing(int(round(extra_px * Pango.SCALE)))
                feat_fn = getattr(Pango, "attr_font_features_new", None)
                if callable(feat_fn):
                    attrs.insert(feat_fn("liga=0, calt=0"))
                layout.set_attributes(attrs)
            except Exception:
                extra_px = body.CODE_FONT_SIZE * max(0.0, float(body.CODE_LINE_HEIGHT) - 1.0)
                layout.set_spacing(int(round(extra_px * Pango.SCALE)))

            inner_rect = Graphene.Rect().init(pad, pad, inner_w, inner_h)
            snapshot.push_clip(inner_rect)
            snapshot.save()
            snapshot.translate(Graphene.Point().init(pad, pad))
            snapshot.append_layout(layout, body.CODE_TEXT_COLOR.to_gdk())
            snapshot.restore()
            snapshot.pop()

            # Soft right-edge fade into #1f2b3e matching prototype `mask-image: linear-gradient(90deg,#000 90%,transparent)`
            _, logical = layout.get_pixel_extents()
            if float(logical.width) > inner_w - 1.0:
                fade_w = min(20.0, max(10.0, inner_w * 0.12))
                fade_x = max(pad, w - pad - fade_w)
                fade_rect = Graphene.Rect().init(fade_x, pad, fade_w + pad, inner_h)
                snapshot.append_linear_gradient(
                    fade_rect,
                    Graphene.Point().init(fade_x, pad),
                    Graphene.Point().init(fade_x + fade_w, pad),
                    [
                        make_gsk_stop(0.0, bg.with_alpha(0.0)),
                        make_gsk_stop(1.0, bg.with_alpha(1.0)),
                    ],
                )

        snapshot.pop()


# ---------------------------------------------------------------------------
# Small GSK Visual Primitives (Key Badge, Rounded Wells, Swatch, Cover Fan)
# ---------------------------------------------------------------------------


class _V15KeyBadgeWidget(Gtk.Widget):
    """Shortcut digit badge (`1..9`, `19×19`, radius `5`, selected blue glow)."""

    def __init__(self) -> None:
        super().__init__()
        self.set_size_request(int(V15Tokens.Footer.KEY_MIN_WIDTH), int(V15Tokens.Footer.KEY_HEIGHT))
        self.set_valign(Gtk.Align.CENTER)
        self.set_can_target(False)
        self.set_overflow(Gtk.Overflow.VISIBLE)
        self._text = ""
        self._is_dark = False
        self._is_selected = False
        self._glow_enabled = True

    def configure(self, text: str, is_dark: bool, is_selected: bool, glow_enabled: bool) -> None:
        self._text = text
        self._is_dark = bool(is_dark)
        self._is_selected = bool(is_selected)
        self._glow_enabled = bool(glow_enabled)
        self.set_visible(bool(text))
        self.queue_draw()

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        if not self._text:
            return
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 2.0 or h < 2.0:
            return
        f = V15Tokens.Footer
        if self._is_selected:
            if self._glow_enabled:
                append_rounded_shadow(snapshot, 0.0, 0.0, w, h, f.KEY_CORNER_RADIUS, f.KEY_SELECTED_GLOW)
            bg = f.KEY_SELECTED_BG
            fg = f.KEY_SELECTED_TEXT
        else:
            bg = f.KEY_DARK_BG if self._is_dark else f.KEY_LIGHT_BG
            fg = f.KEY_DARK_TEXT if self._is_dark else f.KEY_LIGHT_TEXT

        rr = make_rounded_rect(0.0, 0.0, w, h, f.KEY_CORNER_RADIUS)
        snapshot.push_rounded_clip(rr)
        snapshot.append_color(bg.to_gdk(), Graphene.Rect().init(0.0, 0.0, w, h))
        snapshot.pop()

        layout = Pango.Layout.new(self.get_pango_context())
        desc = Pango.FontDescription.from_string(f"Sans Medium {f.KEY_FONT_SIZE:.1f}px")
        layout.set_font_description(desc)
        layout.set_text(self._text, -1)
        _, logical = layout.get_pixel_extents()
        tx = (w - float(logical.width)) * 0.5 - float(logical.x)
        ty = (h - float(logical.height)) * 0.5 - float(logical.y)
        snapshot.save()
        snapshot.translate(Graphene.Point().init(tx, ty))
        snapshot.append_layout(layout, fg.to_gdk())
        snapshot.restore()


class _V15RoundedBoxWidget(Gtk.Widget):
    """Clipped rounded background container (code well, paper well, image well, gradient visual)."""

    def __init__(
        self,
        radius: float = 9.0,
        solid_color: Optional[ColorRGBA] = None,
        gradient_deg: Optional[float] = None,
        gradient_colors: Optional[tuple[ColorRGBA, ColorRGBA]] = None,
    ) -> None:
        super().__init__()
        self.set_layout_manager(Gtk.BinLayout())
        self.set_hexpand(True)
        self.set_vexpand(True)
        self._radius = float(radius)
        self._solid = solid_color
        self._grad_deg = gradient_deg
        self._grad_colors = gradient_colors
        self._child: Optional[Gtk.Widget] = None

    def set_child(self, child: Optional[Gtk.Widget]) -> None:
        if self._child is not None:
            self._child.unparent()
        self._child = child
        if self._child is not None:
            self._child.set_parent(self)

    def do_dispose(self) -> None:
        if self._child is not None:
            self._child.unparent()
            self._child = None
        Gtk.Widget.do_dispose(self)

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 1.0 or h < 1.0:
            return
        rr = make_rounded_rect(0.0, 0.0, w, h, self._radius)
        rect = Graphene.Rect().init(0.0, 0.0, w, h)
        snapshot.push_rounded_clip(rr)
        if self._grad_deg is not None and self._grad_colors is not None:
            p0, p1 = css_gradient_points(self._grad_deg, w, h)
            snapshot.append_linear_gradient(
                rect, p0, p1,
                [make_gsk_stop(0.0, self._grad_colors[0]), make_gsk_stop(1.0, self._grad_colors[1])],
            )
        elif self._solid is not None:
            snapshot.append_color(self._solid.to_gdk(), rect)
        if self._child is not None:
            self.snapshot_child(self._child, snapshot)
        snapshot.pop()


class _V15ColorSwatchWidget(Gtk.Widget):
    """Full-bleed color swatch card visual with adaptive contrast HEX + unit badge."""

    def __init__(self, color: ColorRGBA, color_label: str, unit_label: str = "HEX") -> None:
        super().__init__()
        self.set_hexpand(True)
        self.set_vexpand(True)
        self.set_can_target(False)
        self._color = color
        self._hex_label = color_label
        self._unit_label = unit_label

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 2.0 or h < 2.0:
            return
        r = V15Tokens.Body.VISUAL_CORNER_RADIUS
        rr = make_rounded_rect(0.0, 0.0, w, h, r)
        snapshot.push_rounded_clip(rr)
        snapshot.append_color(self._color.to_gdk(), Graphene.Rect().init(0.0, 0.0, w, h))

        fg = (
            V15Color.hex("#1d2b40")
            if V15Color.relative_luminance(self._color) > 0.62
            else V15Color.hex("#ffffff")
        )
        ctx = self.get_pango_context()
        hex_layout = Pango.Layout.new(ctx)
        hex_layout.set_font_description(
            Pango.FontDescription.from_string(f"Monospace Semi-Bold {V15Tokens.Body.SWATCH_FONT_SIZE:.1f}px")
        )
        hex_layout.set_text(self._hex_label, -1)
        _, hl = hex_layout.get_pixel_extents()

        unit_layout = Pango.Layout.new(ctx)
        unit_layout.set_font_description(
            Pango.FontDescription.from_string(f"Monospace Medium {V15Tokens.Body.SWATCH_BADGE_FONT_SIZE:.1f}px")
        )
        unit_layout.set_text(self._unit_label, -1)
        _, ul = unit_layout.get_pixel_extents()

        snapshot.save()
        snapshot.translate(Graphene.Point().init(11.0 - hl.x, h - 10.0 - hl.height - hl.y))
        snapshot.append_layout(hex_layout, fg.to_gdk())
        snapshot.restore()

        snapshot.save()
        snapshot.translate(Graphene.Point().init(w - 11.0 - ul.width - ul.x, h - 11.0 - ul.height - ul.y))
        snapshot.append_layout(unit_layout, fg.scaled_alpha(0.70).to_gdk())
        snapshot.restore()
        snapshot.pop()


class _V15MusicFanWidget(Gtk.Widget):
    """3-card tilted cover fan visual for audio collections (`.v10covers`)."""

    def __init__(self) -> None:
        super().__init__()
        self.set_hexpand(True)
        self.set_vexpand(True)
        self.set_can_target(False)
        self._audio_identity = V15ContentIdentityRegistry.shared().identity_for_category(LogicalCategory.AUDIO)

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 10.0 or h < 10.0:
            return
        rr = make_rounded_rect(0.0, 0.0, w, h, V15Tokens.Body.VISUAL_CORNER_RADIUS)
        rect = Graphene.Rect().init(0.0, 0.0, w, h)
        snapshot.push_rounded_clip(rr)
        p0, p1 = css_gradient_points(135.0, w, h)
        snapshot.append_linear_gradient(
            rect, p0, p1,
            [make_gsk_stop(0.0, V15Color.hex("#9baed544")), make_gsk_stop(1.0, V15Color.hex("#b9a9d944"))],
        )

        # Draw side covers first, center cover on top
        specs = (
            (-26.0, 3.0, -8.0, V15Color.hex("#6a7ec4")),
            (26.0, 3.0, 7.0, V15Color.hex("#5f92b5")),
            (0.0, -5.0, 0.0, V15Color.hex("#8a65bd")),
        )
        cx = w * 0.5
        cy = h * 0.5
        tile_s = 46.0
        for dx, dy, deg, col in specs:
            snapshot.save()
            snapshot.translate(Graphene.Point().init(cx + dx, cy + dy))
            if abs(deg) > 0.1:
                snapshot.rotate(deg)
            snapshot.translate(Graphene.Point().init(-tile_s * 0.5, -tile_s * 0.5))
            append_rounded_shadow(
                snapshot, 0.0, 0.0, tile_s, tile_s, 7.0,
                V15Tokens.Close.LIGHT_SURFACE_SHADOW,
            )
            trr = make_rounded_rect(0.0, 0.0, tile_s, tile_s, 7.0)
            snapshot.push_rounded_clip(trr)
            snapshot.append_color(col.to_gdk(), Graphene.Rect().init(0.0, 0.0, tile_s, tile_s))
            snapshot.save()
            snapshot.translate(Graphene.Point().init((tile_s - 20.0) * 0.5, (tile_s - 20.0) * 0.5))
            V15Glyphs.append_identity(
                snapshot,
                self._audio_identity,
                size=20.0,
                is_dark=True,
                override_color=ColorRGBA(1.0, 1.0, 1.0, 1.0),
            )
            snapshot.restore()
            snapshot.pop()
            snapshot.restore()

        snapshot.pop()


class _V15VideoVisualWidget(Gtk.Widget):
    """Dark video frame visual with centered 32px translucent circular play badge."""

    def __init__(self) -> None:
        super().__init__()
        self.set_hexpand(True)
        self.set_vexpand(True)
        self.set_can_target(False)

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 10.0 or h < 10.0:
            return
        rr = make_rounded_rect(0.0, 0.0, w, h, V15Tokens.Body.VISUAL_CORNER_RADIUS)
        rect = Graphene.Rect().init(0.0, 0.0, w, h)
        snapshot.push_rounded_clip(rr)
        p0, p1 = css_gradient_points(135.0, w, h)
        snapshot.append_linear_gradient(
            rect, p0, p1,
            [make_gsk_stop(0.0, V15Color.hex("#1b2a42")), make_gsk_stop(1.0, V15Color.hex("#2c4161"))],
        )
        bs = V15Tokens.Body.VIDEO_PLAY_BADGE_SIZE
        pb = Gsk.PathBuilder.new()
        pb.add_circle(Graphene.Point().init(w * 0.5, h * 0.5), bs * 0.5)
        snapshot.append_fill(pb.to_path(), Gsk.FillRule.WINDING, V15Tokens.Body.VIDEO_PLAY_BADGE_BG.to_gdk())
        snapshot.save()
        snapshot.translate(Graphene.Point().init(w * 0.5 - 7.0, h * 0.5 - 8.0))
        V15Glyphs.append_action(snapshot, "play", size=16.0, color=ColorRGBA(1.0, 1.0, 1.0, 1.0))
        snapshot.restore()
        snapshot.pop()


class _V15SourceIconWidget(Gtk.Widget):
    """16×16 rounded 5px source application icon (real Linux icon theme or `#8296b4` fallback)."""

    def __init__(self) -> None:
        super().__init__()
        sz = int(V15Tokens.Footer.SOURCE_ICON_SIZE)
        self.set_size_request(sz, sz)
        self.set_valign(Gtk.Align.CENTER)
        self.set_can_target(False)
        self._paintable: Optional[Gdk.Paintable] = None

    def set_icon_paintable(self, paintable: Optional[Gdk.Paintable]) -> None:
        self._paintable = paintable
        self.queue_draw()

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 2.0 or h < 2.0:
            return
        rr = make_rounded_rect(0.0, 0.0, w, h, V15Tokens.Footer.SOURCE_ICON_CORNER_RADIUS)
        snapshot.push_rounded_clip(rr)
        if self._paintable is not None:
            self._paintable.snapshot(snapshot, w, h)
        else:
            snapshot.append_color(V15Tokens.Footer.SOURCE_FALLBACK_BG.to_gdk(), Graphene.Rect().init(0.0, 0.0, w, h))
            snapshot.save()
            snapshot.translate(Graphene.Point().init((w - 11.0) * 0.5, (h - 11.0) * 0.5))
            V15Glyphs.append_action(snapshot, "more", size=11.0, color=ColorRGBA(1.0, 1.0, 1.0, 1.0), stroke_width=1.8)
            snapshot.restore()
        snapshot.pop()


# ---------------------------------------------------------------------------
# V15 Orbit Card Item (Single Shared Lift Coordinate Space)
# ---------------------------------------------------------------------------


class _V15LiftContainer(Gtk.Widget):
    """Hosts `card_surface` and sibling `close_button` in ONE exact optical coordinate space."""

    def __init__(self, card_surface: V15CardSurfaceWidget, close_button: V15OrbitCloseButton) -> None:
        super().__init__()
        self.set_overflow(Gtk.Overflow.VISIBLE)
        self.card_surface = card_surface
        self.close_button = close_button
        self.card_surface.set_parent(self)
        self.close_button.set_parent(self)

    def do_size_allocate(self, width: int, height: int, baseline: int) -> None:
        self.card_surface.allocate(width, height, baseline, None)
        hit = int(V15Tokens.Close.HIT_SIZE)
        cx = float(width) - V15Tokens.Close.RIGHT_OFFSET - float(hit)
        cy = V15Tokens.Close.TOP_OFFSET
        t = Gsk.Transform.new().translate(Graphene.Point().init(cx, cy))
        self.close_button.allocate(hit, hit, -1, t)

    def do_measure(self, orientation: Gtk.Orientation, for_size: int) -> tuple[int, int, int, int]:
        return self.card_surface.measure(orientation, for_size)

    def do_dispose(self) -> None:
        if self.card_surface is not None:
            self.card_surface.unparent()
            self.card_surface = None  # type: ignore[assignment]
        if self.close_button is not None:
            self.close_button.unparent()
            self.close_button = None  # type: ignore[assignment]
        Gtk.Widget.do_dispose(self)


class V15OrbitCardItem(Gtk.Widget):
    """Complete V15 Orbit rail item (`.rail-item` + `.clip.v10card` + sibling `.clip-remove`)."""

    def __init__(
        self,
        item: ClipboardItem,
        card_w: int,
        card_h: int,
        on_hover_changed: Optional[Callable[[str, bool], None]] = None,
        on_paste_requested: Optional[Callable[[str], None]] = None,
        on_remove_requested: Optional[Callable[[str], None]] = None,
        on_context_menu_requested: Optional[Callable[[str, Gtk.Widget, float, float], None]] = None,
    ) -> None:
        super().__init__()
        self.set_overflow(Gtk.Overflow.VISIBLE)
        self.set_accessible_role(Gtk.AccessibleRole.BUTTON)
        self.set_size_request(card_w, card_h)

        self.item: ClipboardItem = item
        self.identity: ContentIdentity = V15ContentIdentityRegistry.shared().identity(item)
        self._slot_index = 0
        self._is_dark = V15Motion.is_dark_theme()
        self._glow_enabled = V15Motion.glow_enabled()
        self._is_selected = False
        self._is_near = False
        self._is_hovered = False
        self._is_key_card_focused = False
        self._is_key_close_focused = False

        # Animated unified lift (`0 / -2 / -5 / -7`, `320ms cubic-bezier(.2,.9,.25,1.2)`)
        self._lift = 0.0
        self._lift_from = 0.0
        self._lift_to = 0.0
        self._lift_start_us = 0
        self._lift_dur_us = 0

        # Paste feedback overlay transform (`translateY(-22) scale(0.96) opacity(0.30)`)
        self._paste_progress = 0.0
        self._paste_animating = False
        self._paste_start_us = 0

        # Animated header right padding (`12 <-> 43`, `210ms`, leave delay `100ms`)
        self._header_pad_right = V15Tokens.Header.PADDING_RIGHT_DEFAULT
        self._header_pad_from = V15Tokens.Header.PADDING_RIGHT_DEFAULT
        self._header_pad_to = V15Tokens.Header.PADDING_RIGHT_DEFAULT
        self._header_pad_start_us = 0
        self._header_pad_dur_us = 0
        self._is_header_yielded = False

        self._tick_id = 0
        self._body_cache_key = ""
        self._async_image_token = 0
        self._press_start_xy: Optional[tuple[float, float]] = None

        self.on_hover_changed = on_hover_changed
        self.on_paste_requested = on_paste_requested
        self.on_remove_requested = on_remove_requested
        self.on_context_menu_requested = on_context_menu_requested

        self._card_surface = V15CardSurfaceWidget()
        self._close_button = V15OrbitCloseButton(
            on_activate=self._handle_close_activate,
            on_pointer_hover_changed=self._handle_close_hover,
        )
        self._lift_container = _V15LiftContainer(self._card_surface, self._close_button)
        self._lift_container.set_parent(self)

        self._build_card_contents()
        self._install_controllers()
        self.update(item, slot_index=0, is_dark=self._is_dark, glow_enabled=self._glow_enabled)

    def _build_card_contents(self) -> None:
        b = int(V15Tokens.Card.BORDER_WIDTH)
        outer = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=0)
        outer.set_margin_top(b)
        outer.set_margin_bottom(b)
        outer.set_margin_start(b)
        outer.set_margin_end(b)
        outer.set_hexpand(True)
        outer.set_vexpand(True)
        self._card_surface.set_child(outer)

        # Header (`height = 34`, center y = 1 + 17 = 18 == close button center 4 + 14 = 18)
        self._header_box = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=int(V15Tokens.Header.GAP))
        self._header_box.set_size_request(-1, int(V15Tokens.Header.HEIGHT))
        self._header_box.set_valign(Gtk.Align.CENTER)
        self._header_box.set_margin_start(int(V15Tokens.Header.PADDING_LEFT))
        self._header_box.set_margin_end(int(V15Tokens.Header.PADDING_RIGHT_DEFAULT))
        self._header_box.set_hexpand(True)
        self._header_box.set_vexpand(False)

        self._kind_glyph = V15GlyphWidget(size=V15Tokens.Header.GLYPH_SIZE)
        self._kind_label = Gtk.Label(label="")
        self._kind_label.add_css_class("v15-card-kind")
        self._kind_label.set_xalign(0.0)
        self._kind_label.set_ellipsize(Pango.EllipsizeMode.END)
        self._kind_label.set_single_line_mode(True)
        self._kind_label.set_hexpand(True)

        self._time_label = Gtk.Label(label="")
        self._time_label.add_css_class("v15-card-time")
        self._time_label.set_xalign(1.0)
        self._time_label.set_single_line_mode(True)
        self._time_label.set_ellipsize(Pango.EllipsizeMode.NONE)
        self._time_label.set_hexpand(False)

        self._header_box.append(self._kind_glyph)
        self._header_box.append(self._kind_label)
        self._header_box.append(self._time_label)
        outer.append(self._header_box)

        # Body (`.clip-main`, padding `6 12 3`)
        self._body_box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=int(V15Tokens.Body.GAP))
        self._body_box.set_margin_top(int(V15Tokens.Body.PADDING_TOP))
        self._body_box.set_margin_start(int(V15Tokens.Body.PADDING_HORIZONTAL))
        self._body_box.set_margin_end(int(V15Tokens.Body.PADDING_HORIZONTAL))
        self._body_box.set_margin_bottom(int(V15Tokens.Body.PADDING_BOTTOM))
        self._body_box.set_hexpand(True)
        self._body_box.set_vexpand(True)
        self._body_box.set_overflow(Gtk.Overflow.HIDDEN)
        outer.append(self._body_box)

        # Footer (`.clip-foot`, min-height `31`, padding `8 12 10`)
        self._footer_box = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=int(V15Tokens.Footer.GAP))
        self._footer_box.set_size_request(-1, int(V15Tokens.Footer.MIN_HEIGHT))
        self._footer_box.set_margin_start(int(V15Tokens.Footer.PADDING_HORIZONTAL))
        self._footer_box.set_margin_end(int(V15Tokens.Footer.PADDING_HORIZONTAL))
        self._footer_box.set_valign(Gtk.Align.CENTER)
        self._footer_box.set_hexpand(True)
        self._footer_box.set_vexpand(False)

        self._source_icon = _V15SourceIconWidget()
        self._source_label = Gtk.Label(label="")
        self._source_label.add_css_class("v15-card-source")
        self._source_label.set_xalign(0.0)
        self._source_label.set_ellipsize(Pango.EllipsizeMode.END)
        self._source_label.set_single_line_mode(True)
        self._source_label.set_hexpand(True)

        self._pin_glyph = V15GlyphWidget(
            size=V15Tokens.Footer.PIN_GLYPH_SIZE,
            action_name="pin",
            color=V15Tokens.Footer.PIN_COLOR,
        )
        self._key_badge = _V15KeyBadgeWidget()

        self._footer_box.append(self._source_icon)
        self._footer_box.append(self._source_label)
        self._footer_box.append(self._pin_glyph)
        self._footer_box.append(self._key_badge)
        outer.append(self._footer_box)

    def _install_controllers(self) -> None:
        motion = Gtk.EventControllerMotion.new()
        motion.connect("enter", self._on_pointer_enter)
        motion.connect("motion", self._on_pointer_motion)
        motion.connect("leave", self._on_pointer_leave)
        self.add_controller(motion)

        click = Gtk.GestureClick.new()
        click.set_button(1)
        click.connect("pressed", self._on_left_pressed)
        click.connect("released", self._on_left_released)
        click.connect("stopped", self._on_left_stopped)
        self.add_controller(click)

        rclick = Gtk.GestureClick.new()
        rclick.set_button(3)
        rclick.connect("pressed", self._on_right_pressed)
        self.add_controller(rclick)

    def do_size_allocate(self, width: int, height: int, baseline: int) -> None:
        if self._lift_container is None:
            return
        t = Gsk.Transform.new()
        total_y = self._lift
        if self._paste_progress > 0.001:
            p = self._paste_progress
            cx = width * 0.5
            cy = height * 0.5
            sc = 1.0 + (V15Tokens.Card.PASTE_LIFT_SCALE - 1.0) * p
            dy = V15Tokens.Card.PASTE_LIFT_OFFSET_Y * p
            t = (
                t.translate(Graphene.Point().init(cx, cy + total_y + dy))
                .scale(sc, sc)
                .translate(Graphene.Point().init(-cx, -cy))
            )
        elif abs(total_y) > 0.01:
            t = t.translate(Graphene.Point().init(0.0, total_y))
        self._lift_container.allocate(width, height, baseline, t)

    def do_measure(self, orientation: Gtk.Orientation, for_size: int) -> tuple[int, int, int, int]:
        if self._lift_container is None:
            return (0, 0, -1, -1)
        return self._lift_container.measure(orientation, for_size)

    def do_dispose(self) -> None:
        self._stop_tick()
        if self._lift_container is not None:
            self._lift_container.unparent()
            self._lift_container = None  # type: ignore[assignment]
        Gtk.Widget.do_dispose(self)

    def do_unmap(self) -> None:
        self._stop_tick()
        Gtk.Widget.do_unmap(self)

    def set_dimensions(self, width: int, height: int) -> None:
        self.set_size_request(width, height)

    # ------------------------------------------------------------------
    # Data Binding & Visual States
    # ------------------------------------------------------------------

    def update(self, next_item: ClipboardItem, slot_index: int, is_dark: bool, glow_enabled: bool) -> None:
        theme_changed = (self._is_dark != is_dark) or (self._glow_enabled != glow_enabled)
        self.item = next_item
        self.identity = V15ContentIdentityRegistry.shared().identity(next_item)
        self._slot_index = slot_index
        self._is_dark = bool(is_dark)
        self._glow_enabled = bool(glow_enabled)

        if self._is_dark:
            self.add_css_class("v15-dark")
        else:
            self.remove_css_class("v15-dark")

        self._kind_glyph.set_identity(self.identity, is_dark=self._is_dark)
        self._kind_label.set_text(self.identity.display_name)
        self._time_label.set_text(next_item.relative_time)

        show_source = V15Motion.source_visible()
        source_name = V15SourceAttribution.display_name(next_item)
        self._source_icon.set_visible(show_source)
        self._source_label.set_visible(show_source)
        if show_source:
            self._source_label.set_text(source_name)
            gicon = V15SourceAttribution.system_icon(next_item)
            paintable = (
                V15SourceAttribution.resolve_icon_paintable(gicon, 16, self.get_scale_factor())
                if gicon is not None
                else None
            )
            self._source_icon.set_icon_paintable(paintable)

        self._pin_glyph.set_visible(bool(next_item.pinned))
        self._update_shortcut_badge()
        self._close_button.configure_accessibility(next_item.display_title)
        self._close_button.apply_appearance(self._is_dark)

        body_key = (
            f"{next_item.id}:{next_item.sha256}:{self.identity.family.value}:"
            f"{self.identity.subtype}:{self.identity.glyph_id}:"
            f"{next_item.width}x{next_item.height}:{1 if self._is_dark else 0}:"
            f"{len(next_item.effective_text)}:{hash(next_item.effective_text[:64])}:{len(next_item.files)}"
        )
        if body_key != self._body_cache_key or theme_changed:
            self._body_cache_key = body_key
            self._rebuild_body()

        self.update_property(
            [Gtk.AccessibleProperty.LABEL],
            [f"{self.identity.display_name}，{next_item.display_title}，来源 {source_name}，{next_item.relative_time}"],
        )
        self._apply_card_and_close_states(animated=False)

    def set_interaction_state(
        self,
        selected: bool,
        near: bool,
        hovered: bool,
        keyboard_card_focused: bool,
        keyboard_close_focused: bool,
        animated: bool = True,
    ) -> None:
        changed = (
            self._is_selected != selected
            or self._is_near != near
            or self._is_hovered != hovered
            or self._is_key_card_focused != keyboard_card_focused
            or self._is_key_close_focused != keyboard_close_focused
        )
        self._is_selected = bool(selected)
        self._is_near = bool(near)
        self._is_hovered = bool(hovered)
        self._is_key_card_focused = bool(keyboard_card_focused)
        self._is_key_close_focused = bool(keyboard_close_focused)
        if changed:
            self._apply_card_and_close_states(animated=animated)

    def set_suppress_close_for_motion(self, suppressed: bool) -> None:
        self._close_button.set_suppressed(suppressed)

    def capture_snapshot(self) -> Optional[V15CardSnapshot]:
        return capture_widget_snapshot(self._card_surface)

    def play_paste_confirmation(self) -> None:
        self._close_button.set_suppressed(True)
        if not V15Motion.is_enabled() or not self.get_mapped():
            self._paste_progress = 1.0
            self._lift_container.set_opacity(V15Tokens.Card.PASTE_LIFT_OPACITY)
            self.queue_allocate()
            return
        self._paste_animating = True
        self._paste_start_us = GLib.get_monotonic_time()
        self._ensure_tick()

    def reset_paste_confirmation(self) -> None:
        self._close_button.set_suppressed(False)
        self._paste_animating = False
        self._paste_progress = 0.0
        self._lift_container.set_opacity(1.0)
        self.queue_allocate()

    # ------------------------------------------------------------------
    # State Application & Animation Tick
    # ------------------------------------------------------------------

    def _resolve_lift_offset(self) -> float:
        c = V15Tokens.Card
        if self._is_selected:
            return c.LIFT_SELECTED
        if self._is_hovered or self._is_key_card_focused or self._is_key_close_focused:
            return c.LIFT_HOVER
        if self._is_near:
            return c.LIFT_NEAR
        return c.LIFT_DEFAULT

    def _apply_card_and_close_states(self, animated: bool) -> None:
        reveal_affordance = self._is_hovered or self._is_key_card_focused or self._is_key_close_focused
        use_anim = animated and V15Motion.is_enabled() and self.get_mapped()

        # 1. Unified lift in shared coordinate space (`320ms cubic-bezier(.2,.9,.25,1.2)`)
        target_lift = self._resolve_lift_offset()
        if not use_anim:
            self._lift = self._lift_from = self._lift_to = target_lift
            self._lift_dur_us = 0
            self.queue_allocate()
        elif abs(target_lift - self._lift_to) > 0.01:
            self._lift_from = self._lift
            self._lift_to = target_lift
            self._lift_start_us = GLib.get_monotonic_time()
            self._lift_dur_us = int(round(V15Tokens.Card.LIFT_DURATION * 1_000_000))
            self._ensure_tick()

        # 2. Card glass surface (gradient, shadow, glow, specular sheen, lightPass)
        self._card_surface.apply_state(
            is_dark=self._is_dark,
            is_selected=self._is_selected,
            is_hovered=self._is_hovered or self._is_key_card_focused,
            glow_enabled=self._glow_enabled,
            animated=animated,
        )

        # 3. Header time-yield (`padding-right`: 12 <-> 43, `210ms`, leave delay `100ms`)
        self._update_header_time_yield(expanded=reveal_affordance, animated=animated)

        # 4. Sibling close affordance
        self._close_button.set_keyboard_focused(self._is_key_close_focused)
        self._close_button.set_revealed(reveal_affordance, animated=animated)

        # 5. Shortcut badge
        self._update_shortcut_badge()

    def _update_header_time_yield(self, expanded: bool, animated: bool) -> None:
        if expanded == self._is_header_yielded:
            return
        self._is_header_yielded = expanded
        h_tok = V15Tokens.Header
        target_pad = h_tok.PADDING_RIGHT_HOVER if expanded else h_tok.PADDING_RIGHT_DEFAULT
        use_anim = animated and V15Motion.is_enabled() and self.get_mapped()

        if not use_anim:
            self._header_pad_right = self._header_pad_from = self._header_pad_to = target_pad
            self._header_pad_dur_us = 0
            self._header_box.set_margin_end(int(round(target_pad)))
            return

        now = GLib.get_monotonic_time()
        delay_us = 0 if expanded else int(round(h_tok.YIELD_LEAVE_DELAY * 1_000_000))
        self._header_pad_from = self._header_pad_right
        self._header_pad_to = target_pad
        self._header_pad_start_us = now + delay_us
        self._header_pad_dur_us = int(round(h_tok.YIELD_DURATION * 1_000_000))
        self._ensure_tick()

    def _update_shortcut_badge(self) -> None:
        txt = str(self._slot_index + 1) if (0 <= self._slot_index < 9) else ""
        self._key_badge.configure(txt, self._is_dark, self._is_selected, self._glow_enabled)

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
        still = False
        need_alloc = False

        if self._lift_dur_us > 0:
            raw = max(0.0, min(1.0, (now - self._lift_start_us) / float(self._lift_dur_us)))
            eased = V15Tokens.Card.LIFT_CURVE.evaluate(raw)
            self._lift = self._lift_from + (self._lift_to - self._lift_from) * eased
            need_alloc = True
            if raw >= 1.0:
                self._lift = self._lift_to
                self._lift_dur_us = 0
            else:
                still = True

        if self._paste_animating:
            dur_us = max(1.0, V15Tokens.Card.PASTE_FEEDBACK_DURATION * 1_000_000.0)
            raw = max(0.0, min(1.0, (now - self._paste_start_us) / dur_us))
            eased = 1.0 - (1.0 - raw) * (1.0 - raw)
            self._paste_progress = eased
            self._lift_container.set_opacity(1.0 + (V15Tokens.Card.PASTE_LIFT_OPACITY - 1.0) * eased)
            need_alloc = True
            if raw >= 1.0:
                self._paste_animating = False
            else:
                still = True

        if self._header_pad_dur_us > 0:
            if now < self._header_pad_start_us:
                still = True
            else:
                raw = max(0.0, min(1.0, (now - self._header_pad_start_us) / float(self._header_pad_dur_us)))
                eased = V15Tokens.Header.YIELD_CURVE.evaluate(raw)
                self._header_pad_right = self._header_pad_from + (self._header_pad_to - self._header_pad_from) * eased
                self._header_box.set_margin_end(int(round(self._header_pad_right)))
                if raw >= 1.0:
                    self._header_pad_right = self._header_pad_to
                    self._header_box.set_margin_end(int(round(self._header_pad_to)))
                    self._header_pad_dur_us = 0
                else:
                    still = True

        if need_alloc:
            self.queue_allocate()

        if not still:
            self._tick_id = 0
            return False
        return True

    # ------------------------------------------------------------------
    # Pointer Handlers
    # ------------------------------------------------------------------

    def _handle_close_activate(self) -> None:
        if self.on_remove_requested is not None:
            self.on_remove_requested(self.item.id)

    def _handle_close_hover(self, entering: bool) -> None:
        if entering and self.on_hover_changed is not None:
            self.on_hover_changed(self.item.id, True)

    def _on_pointer_enter(self, _ctrl: Gtk.EventControllerMotion, x: float, y: float) -> None:
        self._card_surface.update_specular_point(x, y - self._lift)
        if self.on_hover_changed is not None:
            self.on_hover_changed(self.item.id, True)

    def _on_pointer_motion(self, _ctrl: Gtk.EventControllerMotion, x: float, y: float) -> None:
        self._card_surface.update_specular_point(x, y - self._lift)
        if self.on_hover_changed is not None:
            self.on_hover_changed(self.item.id, True)

    def _on_pointer_leave(self, _ctrl: Gtk.EventControllerMotion) -> None:
        if self.on_hover_changed is not None:
            self.on_hover_changed(self.item.id, False)

    def _on_left_pressed(self, _g: Gtk.GestureClick, _n: int, x: float, y: float) -> None:
        self._press_start_xy = (x, y)

    def _on_left_released(self, _g: Gtk.GestureClick, _n: int, x: float, y: float) -> None:
        start = self._press_start_xy
        self._press_start_xy = None
        if start is None:
            return
        if abs(x - start[0]) > V15Tokens.Rail.DRAG_PAN_THRESHOLD or abs(y - start[1]) > V15Tokens.Rail.DRAG_PAN_THRESHOLD:
            return
        if self.on_paste_requested is not None:
            self.on_paste_requested(self.item.id)

    def _on_left_stopped(self, _g: Gtk.GestureClick) -> None:
        self._press_start_xy = None

    def _on_right_pressed(self, gesture: Gtk.GestureClick, _n: int, x: float, y: float) -> None:
        gesture.set_state(Gtk.EventSequenceState.CLAIMED)
        if self.on_context_menu_requested is not None:
            self.on_context_menu_requested(self.item.id, self, x, y)

    # ------------------------------------------------------------------
    # Content-First Card Body Builders (V10/V14/V15)
    # ------------------------------------------------------------------

    def _clear_body(self) -> None:
        child = self._body_box.get_first_child()
        while child is not None:
            nxt = child.get_next_sibling()
            self._body_box.remove(child)
            child = nxt

    def _make_title_label(self, text: str, max_lines: int = 1) -> Gtk.Label:
        lbl = Gtk.Label(label=text)
        lbl.add_css_class("v15-card-title")
        lbl.set_xalign(0.0)
        lbl.set_hexpand(True)
        lbl.set_ellipsize(Pango.EllipsizeMode.END)
        if max_lines == 1:
            lbl.set_single_line_mode(True)
        else:
            lbl.set_wrap(True)
            lbl.set_wrap_mode(Pango.WrapMode.WORD_CHAR)
            lbl.set_lines(max_lines)
        return lbl

    def _rebuild_body(self) -> None:
        self._async_image_token += 1
        self._clear_body()
        fam = self.identity.family

        if fam == ContentFamily.TEXT:
            self._build_text_body(self.item.effective_text)
        elif fam == ContentFamily.CODE:
            self._build_code_body(self.item.display_title, self.item.effective_text, self.identity.language or "unknown")
        elif fam == ContentFamily.COLOR:
            raw = self.item.effective_text.strip()
            col = V15Color.parse_any(raw) or V15Color.hex("#7898e8")
            self._build_color_body(col, raw.upper(), self.item.display_title)
        elif fam == ContentFamily.IMAGE:
            self._build_image_body(self.item.display_title)
        elif fam == ContentFamily.LINK:
            self._build_link_body(self.item.effective_text.strip())
        elif fam == ContentFamily.DOCUMENT:
            if self.identity.subtype == "csv":
                self._build_code_body(self.item.display_title, self.item.effective_text, "csv")
            else:
                self._build_document_body(self.item.display_title)
        elif fam == ContentFamily.AUDIO:
            self._build_media_body(self.item.display_title, is_video=False, is_music_group=False)
        elif fam == ContentFamily.VIDEO:
            self._build_media_body(self.item.display_title, is_video=True, is_music_group=False)
        elif fam == ContentFamily.COLLECTION:
            if self.identity.glyph_id == "musicgroup":
                self._build_media_body(self.item.display_title, is_video=False, is_music_group=True)
            else:
                self._build_file_collection_body(self.item.display_title, self.item.files)
        else:
            if len(self.item.files) > 1:
                self._build_file_collection_body(self.item.display_title, self.item.files)
            else:
                self._build_semantic_tile_body(self.item.display_title)

    def _build_text_body(self, text: str) -> None:
        lbl = Gtk.Label(label=text)
        lbl.add_css_class("v15-card-text")
        lbl.set_xalign(0.0)
        lbl.set_yalign(0.0)
        lbl.set_hexpand(True)
        lbl.set_wrap(True)
        lbl.set_wrap_mode(Pango.WrapMode.WORD_CHAR)
        lbl.set_ellipsize(Pango.EllipsizeMode.END)
        lbl.set_lines(V15Tokens.Body.TEXT_MAX_LINES)
        lbl.set_vexpand(True)
        self._body_box.append(lbl)

    def _build_code_body(self, title: str, code: str, language: str) -> None:
        self._body_box.append(self._make_title_label(title))

        is_file_kind = (self.item.kind or "").strip().lower() == "file"
        trimmed_code = (code or "").strip()
        trimmed_title = (title or "").strip()
        trimmed_path = (self.item.primary_file_path or "").strip()
        needs_file_snippet = is_file_kind and (
            not trimmed_code
            or trimmed_code == trimmed_title
            or (bool(trimmed_path) and trimmed_code == trimmed_path)
        )

        if not needs_file_snippet and trimmed_code:
            well = V15CodeWellWidget(code, language)
            self._body_box.append(well)
            return

        well = V15CodeWellWidget(trimmed_title, "unknown")
        self._body_box.append(well)
        if not is_file_kind:
            return

        token = self._async_image_token
        target_id = self.item.id

        def _on_snippet(snippet: Optional[str]) -> None:
            if self._async_image_token != token or self.item.id != target_id or not snippet:
                return
            well.set_code(snippet, language)

        _request_code_file_snippet(self.item, _on_snippet)

    def _build_color_body(self, color: ColorRGBA, hex_label: str, title: str) -> None:
        upper = hex_label.upper()
        if upper.startswith("RGB"):
            unit = "RGB"
        elif upper.startswith("HSL"):
            unit = "HSL"
        else:
            unit = "HEX"
        swatch = _V15ColorSwatchWidget(color, upper, unit_label=unit)
        self._body_box.append(swatch)
        self._body_box.append(self._make_title_label(title))

    def _build_image_body(self, title: str) -> None:
        well_bg = V15Tokens.Body.PAPER_WELL_DARK_BG if self._is_dark else V15Tokens.Body.PAPER_WELL_LIGHT_BG
        well = _V15RoundedBoxWidget(radius=V15Tokens.Body.VISUAL_CORNER_RADIUS, solid_color=well_bg)

        overlay = Gtk.Overlay()
        overlay.set_hexpand(True)
        overlay.set_vexpand(True)

        picture = Gtk.Picture()
        # Matches macOS `scaleProportionallyUpOrDown` so small/portrait/wide images never crop.
        picture.set_content_fit(Gtk.ContentFit.CONTAIN)
        picture.set_can_shrink(True)
        picture.set_hexpand(True)
        picture.set_vexpand(True)
        picture.set_visible(False)

        fallback = V15GlyphWidget(
            size=V15Tokens.Body.VISUAL_TILE_GLYPH_SIZE,
            identity=self.identity,
            is_dark=self._is_dark,
        )
        fallback.set_halign(Gtk.Align.CENTER)
        fallback.set_valign(Gtk.Align.CENTER)

        overlay.set_child(picture)
        overlay.add_overlay(fallback)
        well.set_child(overlay)

        title_lbl = self._make_title_label(title)
        self._body_box.append(well)
        self._body_box.append(title_lbl)

        def _apply_tex(tex: Gdk.Texture) -> None:
            picture.set_paintable(tex)
            picture.set_visible(True)
            fallback.set_visible(False)
            if self.item.kind == "image" and (self.item.width <= 0 or self.item.height <= 0):
                tw, th = tex.get_width(), tex.get_height()
                if tw > 0 and th > 0:
                    title_lbl.set_text(f"图片 · {tw} × {th}")

        cache = BoundedPreviewCache.shared()
        cache_key = f"clip:{self.item.id}"
        cached = cache.image(cache_key)
        if cached is not None:
            _apply_tex(cached)
            return
        if self.item.thumbnail_data_url:
            decoded = decode_data_url_texture(self.item.thumbnail_data_url)
            if decoded is not None:
                cache.store_image(cache_key, decoded)
                _apply_tex(decoded)
                return
        if self.item.primary_file_path and os.path.isfile(self.item.primary_file_path):
            try:
                tex = Gdk.Texture.new_from_filename(self.item.primary_file_path)
                cache.store_image(cache_key, tex)
                _apply_tex(tex)
                return
            except Exception:
                pass
        if self.item.kind == "image":
            token = self._async_image_token
            target_id = self.item.id

            def _ok(res: tuple[bytes, str]) -> None:
                if self._async_image_token != token or self.item.id != target_id:
                    return
                tex = texture_from_bytes(res[0])
                if tex is not None:
                    cache.store_image(cache_key, tex)
                    _apply_tex(tex)

            ClipboardStore.shared().api.fetch_item_content(target_id, retries=1, on_success=_ok)

    def _build_link_body(self, raw_url: str) -> None:
        parsed = urlparse(raw_url if "://" in raw_url else f"https://{raw_url}")
        host = re.sub(r"^www\.", "", parsed.netloc or raw_url, flags=re.I)
        first_seg = host.split(".")[0] if host else "URL"
        mark_text = first_seg.capitalize() if first_seg else "URL"
        path_part = (parsed.path or "").rstrip("/")
        path_summary = (host + path_part) if (path_part and path_part != "/") else host
        title_text = self.item.display_title or path_summary

        # Matches macOS `V15OrbitRail.swift` compact 4px vertical stack with top inset 2px.
        stack = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=4)
        stack.set_margin_top(2)
        stack.set_hexpand(True)
        stack.set_vexpand(True)

        mark_row = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=6)
        mark_row.set_valign(Gtk.Align.CENTER)
        mark_lbl = Gtk.Label(label=mark_text)
        mark_lbl.add_css_class("v15-card-link-mark")
        mark_lbl.set_ellipsize(Pango.EllipsizeMode.END)
        mark_lbl.set_single_line_mode(True)
        ink = V15Tokens.Card.DARK_INK if self._is_dark else V15Tokens.Card.LIGHT_INK
        ext_icon = V15GlyphWidget(size=16.0, action_name="external", color=ink.scaled_alpha(0.45))
        mark_row.append(mark_lbl)
        mark_row.append(ext_icon)
        stack.append(mark_row)

        title_lbl = self._make_title_label(title_text, max_lines=2)
        stack.append(title_lbl)

        if host and host != title_text:
            dom_lbl = Gtk.Label(label=host)
            dom_lbl.add_css_class("v15-card-link-domain")
            dom_lbl.set_xalign(0.0)
            dom_lbl.set_ellipsize(Pango.EllipsizeMode.END)
            dom_lbl.set_single_line_mode(True)
            stack.append(dom_lbl)

        extra_desc = ""
        if path_summary and path_summary != title_text:
            extra_desc = path_summary
        elif parsed.query:
            extra_desc = f"?{parsed.query}"
        if extra_desc:
            desc_lbl = Gtk.Label(label=extra_desc)
            desc_lbl.add_css_class("v15-card-link-desc")
            desc_lbl.set_xalign(0.0)
            desc_lbl.set_wrap(True)
            desc_lbl.set_wrap_mode(Pango.WrapMode.WORD_CHAR)
            desc_lbl.set_ellipsize(Pango.EllipsizeMode.END)
            desc_lbl.set_lines(2)
            stack.append(desc_lbl)

        self._body_box.append(stack)

    def _build_document_body(self, title: str) -> None:
        well_bg = V15Tokens.Body.PAPER_WELL_DARK_BG if self._is_dark else V15Tokens.Body.PAPER_WELL_LIGHT_BG
        well = _V15RoundedBoxWidget(radius=V15Tokens.Body.VISUAL_CORNER_RADIUS, solid_color=well_bg)

        is_pdf = (
            self.identity.subtype == "pdf"
            or self.item.mime.lower() == "application/pdf"
            or bool(self.item.primary_file_path and self.item.primary_file_path.lower().endswith(".pdf"))
        )

        if is_pdf:
            overlay = Gtk.Overlay()
            overlay.set_hexpand(True)
            overlay.set_vexpand(True)

            picture = Gtk.Picture()
            picture.set_content_fit(Gtk.ContentFit.CONTAIN)
            picture.set_can_shrink(True)
            picture.set_hexpand(True)
            picture.set_vexpand(True)
            picture.set_margin_top(5)
            picture.set_margin_bottom(3)
            picture.set_margin_start(12)
            picture.set_margin_end(12)
            picture.set_visible(False)

            fallback = V15GlyphWidget(
                size=V15Tokens.Body.VISUAL_TILE_GLYPH_SIZE,
                identity=self.identity,
                is_dark=self._is_dark,
            )
            fallback.set_halign(Gtk.Align.CENTER)
            fallback.set_valign(Gtk.Align.CENTER)

            overlay.set_child(picture)
            overlay.add_overlay(fallback)
            well.set_child(overlay)

            self._body_box.append(well)
            self._body_box.append(self._make_title_label(title))

            token = self._async_image_token
            target_id = self.item.id

            def _apply_pdf_thumb(tex: Optional[Gdk.Texture]) -> None:
                if self._async_image_token != token or self.item.id != target_id or tex is None:
                    return
                picture.set_paintable(tex)
                picture.set_visible(True)
                fallback.set_visible(False)

            _request_pdf_first_page_thumbnail(self.item, _apply_pdf_thumb)
            return

        glyph = V15GlyphWidget(
            size=V15Tokens.Body.VISUAL_TILE_GLYPH_SIZE,
            identity=self.identity,
            is_dark=self._is_dark,
        )
        well.set_child(glyph)
        self._body_box.append(well)
        self._body_box.append(self._make_title_label(title))

    def _build_media_body(self, title: str, is_video: bool, is_music_group: bool) -> None:
        if is_music_group:
            visual: Gtk.Widget = _V15MusicFanWidget()
        elif is_video:
            visual = _V15VideoVisualWidget()
        else:
            well = _V15RoundedBoxWidget(
                radius=V15Tokens.Body.VISUAL_CORNER_RADIUS,
                gradient_deg=135.0,
                gradient_colors=(V15Color.hex("#9baed544"), V15Color.hex("#b9a9d944")),
            )
            well.set_child(
                V15GlyphWidget(
                    size=V15Tokens.Body.VISUAL_TILE_GLYPH_SIZE,
                    identity=self.identity,
                    is_dark=self._is_dark,
                )
            )
            visual = well
        self._body_box.append(visual)
        self._body_box.append(self._make_title_label(title))

    def _build_file_collection_body(self, title: str, files: list[str]) -> None:
        self._body_box.append(self._make_title_label(title))
        lst = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=5)
        lst.set_margin_top(1)
        lst.set_vexpand(True)
        lst.set_overflow(Gtk.Overflow.HIDDEN)
        reg = V15ContentIdentityRegistry.shared()
        for path in files[:4]:
            member_id = reg.identity_for_file_path(path)
            row = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=5)
            row.set_valign(Gtk.Align.CENTER)
            icon = V15GlyphWidget(size=13.0, identity=member_id, is_dark=self._is_dark)
            display_name = os.path.basename(path.rstrip("/")) or path
            name = Gtk.Label(label=display_name)
            name.add_css_class("v15-card-member")
            name.set_xalign(0.0)
            name.set_ellipsize(Pango.EllipsizeMode.MIDDLE)
            name.set_single_line_mode(True)
            name.set_hexpand(True)
            row.append(icon)
            row.append(name)
            lst.append(row)
        if len(files) > 4:
            more = Gtk.Label(label=f"共 {len(files)} 项")
            more.add_css_class("v15-card-member")
            more.set_xalign(0.0)
            more.set_opacity(0.75)
            lst.append(more)
        self._body_box.append(lst)

    def _build_semantic_tile_body(self, title: str) -> None:
        self._body_box.append(self._make_title_label(title))
        well_bg = V15Tokens.Body.PAPER_WELL_DARK_BG if self._is_dark else V15Tokens.Body.PAPER_WELL_LIGHT_BG
        well = _V15RoundedBoxWidget(radius=V15Tokens.Body.VISUAL_CORNER_RADIUS, solid_color=well_bg)
        well.set_child(
            V15GlyphWidget(
                size=V15Tokens.Body.VISUAL_TILE_GLYPH_SIZE,
                identity=self.identity,
                is_dark=self._is_dark,
            )
        )
        self._body_box.append(well)


# ---------------------------------------------------------------------------
# V15 Orbit Rail Viewport Strip (`.shared-orbit .rail`)
# ---------------------------------------------------------------------------


class V15OrbitRailViewport(Gtk.Widget):
    """Horizontally clipped viewport slice of the single logical Orbit rail on one display."""

    def __init__(
        self,
        on_scroll_delta: Optional[Callable[[float], None]] = None,
        on_shift_wheel: Optional[Callable[[float, float, Optional[object]], None]] = None,
        on_drag_pan_began: Optional[Callable[[], float]] = None,
        on_drag_pan_moved: Optional[Callable[[float], None]] = None,
        on_pointer_moved_x: Optional[Callable[[float], None]] = None,
    ) -> None:
        super().__init__()
        self.set_layout_manager(Gtk.BinLayout())
        self.set_hexpand(True)
        self.set_vexpand(True)
        self.set_overflow(Gtk.Overflow.HIDDEN)
        self.set_accessible_role(Gtk.AccessibleRole.GROUP)
        self.update_property([Gtk.AccessibleProperty.LABEL], ["跨屏连续剪贴板历史"])

        self.on_scroll_delta = on_scroll_delta
        self.on_shift_wheel = on_shift_wheel
        self.on_drag_pan_began = on_drag_pan_began
        self.on_drag_pan_moved = on_drag_pan_moved
        self.on_pointer_moved_x = on_pointer_moved_x

        self._overlay = Gtk.Overlay()
        self._overlay.set_hexpand(True)
        self._overlay.set_vexpand(True)
        self._overlay.set_parent(self)

        self._canvas = Gtk.Fixed()
        self._canvas.set_hexpand(True)
        self._canvas.set_vexpand(True)
        self._canvas.set_overflow(Gtk.Overflow.VISIBLE)
        self._overlay.set_child(self._canvas)

        self.empty_label = Gtk.Label(label="该类型暂无记录")
        self.empty_label.add_css_class("v15-orbit-empty")
        self.empty_label.set_halign(Gtk.Align.CENTER)
        self.empty_label.set_valign(Gtk.Align.CENTER)
        self.empty_label.set_visible(False)
        self.empty_label.set_can_target(False)
        self._overlay.add_overlay(self.empty_label)

        self._drag_start_scroll = 0.0
        self._is_dragging = False
        self._card_positions: dict[V15OrbitCardItem, tuple[float, float]] = {}

        # Transient per-card transform offsets (arrival stagger, capture reflow shift)
        self._card_offsets: dict[V15OrbitCardItem, tuple[float, float, float]] = {}
        self._card_anims: list[dict[str, object]] = []

        # Category vertical slide enter animation on mounted cards (pure Gsk.Transform, zero relayout)
        self._cat_anim_active = False
        self._cat_start_us = 0
        self._cat_from_y = 0.0
        self._cat_offset_y = 0.0
        self._cat_dur_us = 0
        self._tick_id = 0

        self._install_controllers()

    def _install_controllers(self) -> None:
        scroll = Gtk.EventControllerScroll.new(Gtk.EventControllerScrollFlags.BOTH_AXES)
        scroll.connect("scroll", self._on_scroll)
        self.add_controller(scroll)

        drag = Gtk.GestureDrag.new()
        drag.set_button(1)
        drag.connect("drag-begin", self._on_drag_begin)
        drag.connect("drag-update", self._on_drag_update)
        drag.connect("drag-end", self._on_drag_end)
        self.add_controller(drag)

        motion = Gtk.EventControllerMotion.new()
        motion.connect("motion", self._on_motion)
        self.add_controller(motion)

    def do_dispose(self) -> None:
        self._stop_tick()
        self._card_positions.clear()
        self._card_offsets.clear()
        self._card_anims.clear()
        if self._overlay is not None:
            self._overlay.unparent()
            self._overlay = None  # type: ignore[assignment]
        Gtk.Widget.do_dispose(self)

    def do_unmap(self) -> None:
        self._stop_tick()
        Gtk.Widget.do_unmap(self)

    def mount_card(self, card: V15OrbitCardItem, local_x: float, local_y: float) -> None:
        if card.get_parent() is not self._canvas:
            self._canvas.put(card, 0.0, 0.0)
        self._card_positions[card] = (local_x, local_y)
        self._apply_card_transform(card)

    def unmount_card(self, card: V15OrbitCardItem) -> None:
        self._card_positions.pop(card, None)
        self._card_offsets.pop(card, None)
        self._card_anims = [a for a in self._card_anims if a["card"] is not card]
        if card.get_parent() is self._canvas:
            self._canvas.remove(card)

    def _apply_card_transform(self, card: V15OrbitCardItem) -> None:
        if card.get_parent() is not self._canvas:
            return
        bx, by = self._card_positions.get(card, (0.0, 0.0))
        ox, oy, _op = self._card_offsets.get(card, (0.0, 0.0, 1.0))
        t = Gsk.Transform.new().translate(Graphene.Point().init(bx + ox, by + oy + self._cat_offset_y))
        self._canvas.set_child_transform(card, t)

    def animate_card_arrival(self, card: V15OrbitCardItem, stagger_index: int) -> None:
        if not V15Motion.is_enabled() or not self.get_mapped():
            return
        sh = V15Tokens.Shell
        clamped = min(stagger_index, sh.CARD_ARRIVAL_MAX_STAGGER_INDEX)
        delay_us = int(round(clamped * sh.CARD_ARRIVAL_STAGGER * 1_000_000))
        now = GLib.get_monotonic_time()
        self._card_anims = [a for a in self._card_anims if not (a["card"] is card and a["kind"] == "arrival")]
        self._card_offsets[card] = (0.0, sh.CARD_ARRIVAL_OFFSET_Y, 0.0)
        card.set_opacity(0.0)
        self._apply_card_transform(card)
        self._card_anims.append({
            "kind": "arrival",
            "card": card,
            "start_us": now + delay_us,
            "dur_us": int(round(sh.CARD_ARRIVAL_DURATION * 1_000_000)),
            "from_x": 0.0,
            "from_y": sh.CARD_ARRIVAL_OFFSET_Y,
            "curve": sh.CARD_ARRIVAL_CURVE,
            "fade": True,
        })
        self._ensure_tick()

    def animate_card_shift_x(self, card: V15OrbitCardItem, from_dx: float) -> None:
        if not V15Motion.is_enabled() or not self.get_mapped() or abs(from_dx) < 0.5:
            return
        now = GLib.get_monotonic_time()
        self._card_anims = [a for a in self._card_anims if not (a["card"] is card and a["kind"] == "shift")]
        self._card_offsets[card] = (from_dx, 0.0, float(card.get_opacity()))
        self._apply_card_transform(card)
        self._card_anims.append({
            "kind": "shift",
            "card": card,
            "start_us": now,
            "dur_us": int(round(V15Tokens.Particles.CAPTURE_REFLOW_DURATION * 1_000_000)),
            "from_x": from_dx,
            "from_y": 0.0,
            "curve": V15Tokens.Particles.CAPTURE_REFLOW_CURVE,
            "fade": False,
        })
        self._ensure_tick()

    def animate_card_gentle_rise(self, card: V15OrbitCardItem) -> None:
        """Used when particles are off but motion is on (300ms rise + fade)."""
        if not V15Motion.is_enabled() or not self.get_mapped():
            return
        now = GLib.get_monotonic_time()
        self._card_offsets[card] = (0.0, 12.0, 0.0)
        card.set_opacity(0.0)
        self._apply_card_transform(card)
        self._card_anims.append({
            "kind": "rise",
            "card": card,
            "start_us": now,
            "dur_us": 300_000,
            "from_x": 0.0,
            "from_y": 12.0,
            "curve": V15Tokens.Close.SCALE_CURVE,
            "fade": True,
        })
        self._ensure_tick()

    def play_category_enter_slide(self, moving_down: bool) -> None:
        if not V15Motion.is_enabled() or not self.get_mapped():
            self._cat_anim_active = False
            self._cat_offset_y = 0.0
            self._canvas.set_opacity(1.0)
            for card in list(self._card_positions.keys()):
                self._apply_card_transform(card)
            return
        r = V15Tokens.Rail
        self._cat_from_y = r.CATEGORY_ENTER_OFFSET_Y if moving_down else -r.CATEGORY_ENTER_OFFSET_Y
        self._cat_offset_y = self._cat_from_y
        self._cat_start_us = GLib.get_monotonic_time()
        self._cat_dur_us = int(round(r.CATEGORY_ENTER_DURATION * 1_000_000))
        self._cat_anim_active = True
        self._canvas.set_opacity(0.0)
        for card in list(self._card_positions.keys()):
            self._apply_card_transform(card)
        self._ensure_tick()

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
        still = False

        if self._cat_anim_active:
            raw = max(0.0, min(1.0, (now - self._cat_start_us) / float(max(1, self._cat_dur_us))))
            eased = V15Tokens.Rail.CATEGORY_ENTER_CURVE.evaluate(raw)
            self._canvas.set_opacity(eased)
            self._cat_offset_y = self._cat_from_y * (1.0 - eased)
            if raw >= 1.0:
                self._cat_anim_active = False
                self._cat_offset_y = 0.0
                self._canvas.set_opacity(1.0)
            else:
                still = True
            for card in list(self._card_positions.keys()):
                self._apply_card_transform(card)

        if self._card_anims:
            alive: list[dict[str, object]] = []
            for anim in self._card_anims:
                card: V15OrbitCardItem = anim["card"]  # type: ignore[assignment]
                if card.get_parent() is not self._canvas:
                    continue
                start_us: int = anim["start_us"]  # type: ignore[assignment]
                dur_us: int = anim["dur_us"]  # type: ignore[assignment]
                if now < start_us:
                    alive.append(anim)
                    still = True
                    continue
                raw = max(0.0, min(1.0, (now - start_us) / float(max(1, dur_us))))
                curve = anim["curve"]
                eased = curve.evaluate(raw)  # type: ignore[union-attr]
                fx: float = anim["from_x"]  # type: ignore[assignment]
                fy: float = anim["from_y"]  # type: ignore[assignment]
                fade: bool = bool(anim["fade"])
                ox = fx * (1.0 - eased)
                oy = fy * (1.0 - eased)
                op = eased if fade else float(card.get_opacity())
                self._card_offsets[card] = (ox, oy, op)
                if fade:
                    card.set_opacity(op)
                self._apply_card_transform(card)
                if raw < 1.0:
                    alive.append(anim)
                    still = True
                else:
                    self._card_offsets.pop(card, None)
                    if fade:
                        card.set_opacity(1.0)
                    self._apply_card_transform(card)
            self._card_anims = alive

        if not still:
            self._tick_id = 0
            return False
        return True

    # ------------------------------------------------------------------
    # Input Routing
    # ------------------------------------------------------------------

    def _on_scroll(self, ctrl: Gtk.EventControllerScroll, dx: float, dy: float) -> bool:
        state = ctrl.get_current_event_state()
        unit = ctrl.get_unit() if hasattr(ctrl, "get_unit") else None
        if bool(state & Gdk.ModifierType.SHIFT_MASK):
            if self.on_shift_wheel is not None:
                self.on_shift_wheel(dx, dy, unit)
            return True

        raw = dy if abs(dy) > abs(dx) else dx
        if unit is not None and hasattr(Gdk, "ScrollUnit") and unit == Gdk.ScrollUnit.SURFACE:
            delta = raw
        else:
            delta = raw * 56.0 if abs(raw) <= 3.0 else raw * 1.1
        if abs(delta) > 0.01 and self.on_scroll_delta is not None:
            self.on_scroll_delta(delta)
        return True

    def _on_drag_begin(self, _g: Gtk.GestureDrag, _x: float, _y: float) -> None:
        self._is_dragging = False
        self._drag_start_scroll = self.on_drag_pan_began() if self.on_drag_pan_began is not None else 0.0

    def _on_drag_update(self, _g: Gtk.GestureDrag, offset_x: float, _offset_y: float) -> None:
        if not self._is_dragging and abs(offset_x) > V15Tokens.Rail.DRAG_PAN_THRESHOLD:
            self._is_dragging = True
        if self._is_dragging and self.on_drag_pan_moved is not None:
            self.on_drag_pan_moved(self._drag_start_scroll - offset_x)

    def _on_drag_end(self, _g: Gtk.GestureDrag, _offset_x: float, _offset_y: float) -> None:
        self._is_dragging = False

    def _on_motion(self, _ctrl: Gtk.EventControllerMotion, x: float, _y: float) -> None:
        if self.on_pointer_moved_x is not None:
            self.on_pointer_moved_x(x)
