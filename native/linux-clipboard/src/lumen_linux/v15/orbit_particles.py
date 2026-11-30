"""Single-clock soft cotton-dust particle & motion engine for Paste Lumen V15 Orbit.

Implements README-Lumen-V15.md §8, §16.3, §16.4, §17.2, §18.4, A39–A43, A49–A51, A65–A66:
- Cached premultiplied 32×32 soft radial glow sprites (`Gdk.MemoryTexture`, zero pycairo,
  zero sharp star/cross flares).
- Real card texture capture (`Gtk.WidgetPaintable` + `Gsk.CairoRenderer` + `Gdk.TextureDownloader`)
  for authentic per-particle RGBA sampling and diagonal feathered alpha-mask deconstruction /
  reverse aggregation via `snapshot.push_mask(Gsk.MaskMode.ALPHA)`.
- Two-phase Soft Dissolution: `480ms` diagonal front, `320–500ms` cotton-dust particles
  (peak alpha `0.58`), `920ms` hold strictly locked until all tail particles extinguish,
  then `420ms` continuous slot reflow.
- Reverse `900ms` soft capture / undo aggregation.
- Shared monotonic clock driving all participating bottom display viewports simultaneously,
  automatically stopping whenever idle so hidden/idle Orbit consumes zero CPU/GPU.
"""

from __future__ import annotations

import math
import random
import uuid
from dataclasses import dataclass
from typing import Callable, Optional

from gi.repository import Graphene, Gsk

from ..capabilities import Gdk, GLib, Gtk
from .identity import LogicalCategory
from .materials import css_gradient_points, make_rounded_rect
from .tokens import ColorRGBA, V15Color, V15CubicBezier, V15Motion, V15Tokens, make_gsk_stop


# ---------------------------------------------------------------------------
# Cached 32×32 Soft Radial Cotton-Light Sprites (`v13Sprite`, §18.4)
# ---------------------------------------------------------------------------

_SPRITE_SIZE = 32
_SPRITE_DISTS: tuple[float, ...] = tuple(
    math.hypot((x + 0.5) - 16.0, (y + 0.5) - 16.0)
    for y in range(_SPRITE_SIZE)
    for x in range(_SPRITE_SIZE)
)


def _eval_v13_radial_alpha(dist: float, glow_enabled: bool) -> float:
    """Exact stops from `paste-lumen-v15.html` line 647 `v13Sprite`."""
    alpha = 0.0
    if glow_enabled:
        if dist <= 1.0:
            alpha = 0.88
        elif dist < 15.0:
            t = (dist - 1.0) / 14.0
            # stops: 0.0->0.88, 0.20->0.60, 0.44->0.27, 0.72->0.07, 1.0->0.0
            if t < 0.20:
                u = t / 0.20
                alpha = 0.88 + (0.60 - 0.88) * u
            elif t < 0.44:
                u = (t - 0.20) / 0.24
                alpha = 0.60 + (0.27 - 0.60) * u
            elif t < 0.72:
                u = (t - 0.44) / 0.28
                alpha = 0.27 + (0.07 - 0.27) * u
            else:
                u = (t - 0.72) / 0.28
                alpha = 0.07 * (1.0 - u)

    core_r = 1.4 if glow_enabled else 3.0
    if dist < core_r + 0.6:
        cov = max(0.0, min(1.0, (core_r + 0.6 - dist) / 1.2))
        core_a = 0.64 * cov
        alpha = core_a + alpha * (1.0 - core_a)
    return max(0.0, min(1.0, alpha))


_GLOW_ALPHA_LUT: tuple[float, ...] = tuple(_eval_v13_radial_alpha(d, True) for d in _SPRITE_DISTS)
_NOGLOW_ALPHA_LUT: tuple[float, ...] = tuple(_eval_v13_radial_alpha(d, False) for d in _SPRITE_DISTS)


class V15SoftSpriteCache:
    """LRU cache of 32×32 premultiplied `Gdk.MemoryTexture` soft radial glow sprites."""

    _instance: Optional["V15SoftSpriteCache"] = None

    def __init__(self, capacity: int = 64) -> None:
        self._capacity = capacity
        self._cache: dict[tuple[int, int, int, bool], Gdk.Texture] = {}
        self._order: list[tuple[int, int, int, bool]] = []

    @classmethod
    def shared(cls) -> "V15SoftSpriteCache":
        if cls._instance is None:
            cls._instance = cls()
        return cls._instance

    def sprite(self, color: ColorRGBA, glow_enabled: bool) -> Gdk.Texture:
        rq = max(0, min(31, int(round(color.r * 31.0))))
        gq = max(0, min(31, int(round(color.g * 31.0))))
        bq = max(0, min(31, int(round(color.b * 31.0))))
        key = (rq, gq, bq, bool(glow_enabled))
        cached = self._cache.get(key)
        if cached is not None:
            return cached

        rf = rq / 31.0 * 255.0
        gf = gq / 31.0 * 255.0
        bf = bq / 31.0 * 255.0
        lut = _GLOW_ALPHA_LUT if glow_enabled else _NOGLOW_ALPHA_LUT
        buf = bytearray(_SPRITE_SIZE * _SPRITE_SIZE * 4)
        idx = 0
        for a in lut:
            ai = int(a * 255.0 + 0.5)
            if ai > 0:
                buf[idx] = int(rf * a + 0.5)
                buf[idx + 1] = int(gf * a + 0.5)
                buf[idx + 2] = int(bf * a + 0.5)
                buf[idx + 3] = ai
            idx += 4

        tex = Gdk.MemoryTexture.new(
            _SPRITE_SIZE,
            _SPRITE_SIZE,
            Gdk.MemoryFormat.R8G8B8A8_PREMULTIPLIED,
            GLib.Bytes.new(bytes(buf)),
            _SPRITE_SIZE * 4,
        )
        if len(self._order) >= self._capacity:
            evicted = self._order.pop(0)
            self._cache.pop(evicted, None)
        self._cache[key] = tex
        self._order.append(key)
        return tex


# ---------------------------------------------------------------------------
# Real Card Texture Capture & RGBA Color Sampler (§16.3, §18.4)
# ---------------------------------------------------------------------------


@dataclass
class V15CardSnapshot:
    texture: Gdk.Texture
    sample_w: int
    sample_h: int
    sample_rgba: bytes


def capture_widget_snapshot(widget: Gtk.Widget) -> Optional[V15CardSnapshot]:
    """Captures a live GTK4 widget into a `Gdk.Texture` plus a 32×32 RGBA sample buffer."""
    w = int(widget.get_width())
    h = int(widget.get_height())
    if w <= 2 or h <= 2 or not widget.get_mapped():
        return None
    try:
        paintable = Gtk.WidgetPaintable.new(widget)
        snap = Gtk.Snapshot.new()
        paintable.snapshot(snap, float(w), float(h))
        node = snap.to_node()
        if node is None:
            return None

        # Downsampled 32×32 node for fast particle color sampling
        sample_w = 32
        sample_h = 32
        snap_small = Gtk.Snapshot.new()
        snap_small.scale(sample_w / float(w), sample_h / float(h))
        paintable.snapshot(snap_small, float(w), float(h))
        node_small = snap_small.to_node()

        renderer = Gsk.CairoRenderer.new()
        if not renderer.realize(None):
            return None
        try:
            tex = renderer.render_texture(node, Graphene.Rect().init(0.0, 0.0, float(w), float(h)))
            sample_rgba = b""
            if node_small is not None:
                tex_small = renderer.render_texture(
                    node_small,
                    Graphene.Rect().init(0.0, 0.0, float(sample_w), float(sample_h)),
                )
                dl = Gdk.TextureDownloader.new(tex_small)
                dl.set_format(Gdk.MemoryFormat.R8G8B8A8)
                gbytes, _stride = dl.download_bytes()
                sample_rgba = bytes(gbytes.get_data() or b"")
            return V15CardSnapshot(texture=tex, sample_w=sample_w, sample_h=sample_h, sample_rgba=sample_rgba)
        finally:
            renderer.unrealize()
    except Exception:
        return None


class _TextureSampler:
    def __init__(self, snap: Optional[V15CardSnapshot], fallback_palette: tuple[ColorRGBA, ...]) -> None:
        self._palette = fallback_palette or V15Tokens.Particles.FALLBACK_PALETTE_DEFAULT
        if snap is not None and len(snap.sample_rgba) >= snap.sample_w * snap.sample_h * 4:
            self._w = snap.sample_w
            self._h = snap.sample_h
            self._data = snap.sample_rgba
        else:
            self._w = 0
            self._h = 0
            self._data = b""

    def color_at(self, u: float, v: float, fallback_idx: int) -> ColorRGBA:
        if self._w <= 0 or self._h <= 0:
            return self._palette[abs(fallback_idx) % len(self._palette)]
        px = max(0, min(self._w - 1, int(round(u * (self._w - 1)))))
        py = max(0, min(self._h - 1, int(round(v * (self._h - 1)))))
        off = (py * self._w + px) * 4
        a = self._data[off + 3] / 255.0
        if a <= 0.15:
            return self._palette[abs(fallback_idx) % len(self._palette)]
        sampled = ColorRGBA(
            self._data[off] / 255.0,
            self._data[off + 1] / 255.0,
            self._data[off + 2] / 255.0,
            1.0,
        )
        lum = V15Color.relative_luminance(sampled)
        lift = 0.42 if lum < 0.25 else 0.22
        return V15Color.mix(sampled, V15Color.hex("#eaf6ff"), lift)


# ---------------------------------------------------------------------------
# Particle & Value Animation Tasks
# ---------------------------------------------------------------------------


@dataclass(frozen=True)
class V15SoftParticle:
    u: float
    v: float
    phase: float
    start_delay: float
    life: float
    dx: float
    dy: float
    base_size: float
    seed: float
    color: ColorRGBA


@dataclass(frozen=True)
class V15Rect:
    x: float
    y: float
    width: float
    height: float

    @property
    def max_x(self) -> float:
        return self.x + self.width

    @property
    def max_y(self) -> float:
        return self.y + self.height

    @property
    def mid_x(self) -> float:
        return self.x + self.width * 0.5

    @property
    def mid_y(self) -> float:
        return self.y + self.height * 0.5


class V15ParticleFieldTask:
    def __init__(
        self,
        item_id: str,
        kind: str,  # "dissolve" | "capture"
        start_time_s: float,
        hold_duration_s: float,
        particles_enabled: bool,
        glow_enabled: bool,
        snapshot: Optional[V15CardSnapshot],
        particles: list[V15SoftParticle],
        anchor_provider: Callable[[], Optional[V15Rect]],
        on_finished: Callable[[], None],
    ) -> None:
        self.id = uuid.uuid4().hex
        self.item_id = item_id
        self.kind = kind
        self.start_time_s = start_time_s
        self.hold_duration_s = hold_duration_s
        self.particles_enabled = particles_enabled
        self.glow_enabled = glow_enabled
        self.snapshot = snapshot
        self.particles = particles
        self.anchor_provider = anchor_provider
        self.on_finished = on_finished
        self.is_finished = False


class _ValueAnimationTask:
    def __init__(
        self,
        start_time_s: float,
        duration_s: float,
        curve: V15CubicBezier,
        on_update: Callable[[float], None],
        on_finish: Callable[[], None],
    ) -> None:
        self.id = uuid.uuid4().hex
        self.start_time_s = start_time_s
        self.duration_s = duration_s
        self.curve = curve
        self.on_update = on_update
        self.on_finish = on_finish


def _now_s() -> float:
    return GLib.get_monotonic_time() / 1_000_000.0


class V15OrbitParticleEngine:
    """Single monotonic clock coordinating all Orbit particles, dissolves, captures, and reflows."""

    def __init__(self) -> None:
        self.field_tasks: list[V15ParticleFieldTask] = []
        self._value_tasks: list[_ValueAnimationTask] = []
        self._overlays: list["V15OrbitParticlesOverlayWidget"] = []
        self._tick_host: Optional["V15OrbitParticlesOverlayWidget"] = None
        self._tick_id = 0
        self._timeout_id = 0

    def attach_overlay(self, overlay: "V15OrbitParticlesOverlayWidget") -> None:
        if overlay not in self._overlays:
            self._overlays.append(overlay)

    def detach_overlay(self, overlay: "V15OrbitParticlesOverlayWidget") -> None:
        if overlay in self._overlays:
            self._overlays.remove(overlay)
        if self._tick_host is overlay:
            self._stop_clock()
            if self.field_tasks or self._value_tasks:
                self._ensure_clock_running()

    # ------------------------------------------------------------------
    # Soft Dissolution (§17.2, §18.4, A39, A49–A51, A65)
    # ------------------------------------------------------------------

    def start_dissolve(
        self,
        item_id: str,
        category: LogicalCategory,
        swatch_color: Optional[ColorRGBA],
        snapshot: Optional[V15CardSnapshot],
        initial_frame: V15Rect,
        particles_enabled: bool,
        glow_enabled: bool,
        anchor_provider: Callable[[], Optional[V15Rect]],
        on_particles_finished: Callable[[], None],
    ) -> str:
        self.cancel_field_tasks(item_id)

        p_tok = V15Tokens.Particles
        hold = p_tok.DISSOLVE_HOLD_DURATION if particles_enabled else p_tok.DISSOLVE_NO_PARTICLES_HOLD_DURATION
        palette = self._palette_for(category, swatch_color)
        particles: list[V15SoftParticle] = []

        if particles_enabled and initial_frame.width > 8.0 and initial_frame.height > 8.0:
            sampler = _TextureSampler(snapshot, palette)
            nx = max(12, int(round(initial_frame.width / 5.5)))
            ny = max(15, int(round(initial_frame.height / 5.5)))
            while nx * ny > 380:
                nx = max(10, nx - 2)
                ny = max(12, ny - 2)

            for y in range(ny):
                for x in range(nx):
                    u = (x + 0.18 + random.random() * 0.64) / float(nx)
                    v = (y + 0.18 + random.random() * 0.64) / float(ny)
                    phase = 0.62 * u + 0.38 * (1.0 - v) + random.random() * 0.12
                    start_delay = p_tok.DISSOLVE_PARTICLE_START_BASE + phase * p_tok.DISSOLVE_PARTICLE_PHASE_SPAN
                    life = p_tok.DISSOLVE_PARTICLE_LIFE_MIN + random.random() * p_tok.DISSOLVE_PARTICLE_LIFE_RANGE
                    clamped_life = min(life, max(0.22, hold - start_delay))
                    dx = 8.0 + random.random() * 37.0 + (u - 0.5) * 22.0
                    dy = -10.0 - random.random() * 43.0 + (v - 0.5) * 18.0
                    size = 0.6 + math.pow(random.random(), 1.7) * 1.5
                    seed = random.random() * (2.0 * math.pi)
                    color = sampler.color_at(u, v, x + y * 3)
                    particles.append(
                        V15SoftParticle(
                            u=u, v=v, phase=phase, start_delay=start_delay, life=clamped_life,
                            dx=dx, dy=dy, base_size=size, seed=seed, color=color,
                        )
                    )

        task = V15ParticleFieldTask(
            item_id=item_id,
            kind="dissolve",
            start_time_s=_now_s(),
            hold_duration_s=hold,
            particles_enabled=particles_enabled,
            glow_enabled=glow_enabled,
            snapshot=snapshot,
            particles=particles,
            anchor_provider=anchor_provider,
            on_finished=on_particles_finished,
        )
        self.field_tasks.append(task)
        self._ensure_clock_running()
        self._redraw_overlays()
        return task.id

    # ------------------------------------------------------------------
    # Soft Capture / Undo Aggregation (§16.4, §18.4, A40, A50)
    # ------------------------------------------------------------------

    def start_capture(
        self,
        item_id: str,
        category: LogicalCategory,
        swatch_color: Optional[ColorRGBA],
        snapshot: Optional[V15CardSnapshot],
        initial_frame: V15Rect,
        glow_enabled: bool,
        anchor_provider: Callable[[], Optional[V15Rect]],
        on_finished: Callable[[], None],
    ) -> str:
        self.cancel_field_tasks(item_id)
        active_captures = [t for t in self.field_tasks if t.kind == "capture"]
        if len(active_captures) >= 3:
            self.cancel_field_task(active_captures[0].id)

        palette = self._palette_for(category, swatch_color)
        sampler = _TextureSampler(snapshot, palette)
        count = min(360, max(160, int((initial_frame.width * initial_frame.height) / 110.0)))
        particles: list[V15SoftParticle] = []

        for i in range(count):
            u = random.random()
            v = random.random()
            if i % 4 == 0:
                u = 0.025 if (i % 8 == 0) else 0.975
            phase = 0.62 * u + 0.38 * (1.0 - v)
            angle = random.random() * (2.0 * math.pi)
            dist = 15.0 + random.random() * 62.0
            dx = math.cos(angle) * dist + 24.0
            dy = math.sin(angle) * dist - 28.0
            size = 0.5 + random.random() * 1.35
            seed = random.random() * (2.0 * math.pi)
            color = sampler.color_at(u, v, i)
            particles.append(
                V15SoftParticle(
                    u=u, v=v, phase=phase, start_delay=0.0, life=0.53,
                    dx=dx, dy=dy, base_size=size, seed=seed, color=color,
                )
            )

        task = V15ParticleFieldTask(
            item_id=item_id,
            kind="capture",
            start_time_s=_now_s(),
            hold_duration_s=V15Tokens.Particles.CAPTURE_DURATION,
            particles_enabled=True,
            glow_enabled=glow_enabled,
            snapshot=snapshot,
            particles=particles,
            anchor_provider=anchor_provider,
            on_finished=on_finished,
        )
        self.field_tasks.append(task)
        self._ensure_clock_running()
        self._redraw_overlays()
        return task.id

    def cancel_field_tasks(self, item_id: str) -> None:
        matching = [t for t in self.field_tasks if t.item_id == item_id]
        if not matching:
            return
        self.field_tasks = [t for t in self.field_tasks if t.item_id != item_id]
        for task in matching:
            if not task.is_finished:
                task.is_finished = True
                if task.kind == "capture":
                    task.on_finished()
        self._redraw_overlays()
        self._stop_clock_if_idle()

    def cancel_field_task(self, task_id: str) -> None:
        for i, task in enumerate(self.field_tasks):
            if task.id == task_id:
                self.field_tasks.pop(i)
                if not task.is_finished:
                    task.is_finished = True
                    if task.kind == "capture":
                        task.on_finished()
                self._redraw_overlays()
                self._stop_clock_if_idle()
                return

    # ------------------------------------------------------------------
    # Shared Clock Value Animations (Reflow, Smooth Scroll, Restore Expand)
    # ------------------------------------------------------------------

    def start_value_animation(
        self,
        duration_s: float,
        curve: V15CubicBezier,
        on_update: Callable[[float], None],
        on_finish: Callable[[], None],
    ) -> str:
        if duration_s <= 0.0 or not V15Motion.is_enabled():
            on_update(1.0)
            on_finish()
            return ""
        task = _ValueAnimationTask(
            start_time_s=_now_s(),
            duration_s=duration_s,
            curve=curve,
            on_update=on_update,
            on_finish=on_finish,
        )
        self._value_tasks.append(task)
        self._ensure_clock_running()
        return task.id

    def cancel_value_animation(self, anim_id: Optional[str]) -> None:
        if not anim_id:
            return
        self._value_tasks = [t for t in self._value_tasks if t.id != anim_id]
        self._stop_clock_if_idle()

    def stop_all(self) -> None:
        pending_captures = [t for t in self.field_tasks if t.kind == "capture" and not t.is_finished]
        self.field_tasks.clear()
        self._value_tasks.clear()
        self._stop_clock()
        for task in pending_captures:
            task.is_finished = True
            task.on_finished()
        self._redraw_overlays()

    # ------------------------------------------------------------------
    # Unified Clock Driver
    # ------------------------------------------------------------------

    def _ensure_clock_running(self) -> None:
        if self._tick_id or self._timeout_id:
            return
        mapped_host = next((ov for ov in self._overlays if ov.get_mapped()), None)
        if mapped_host is not None:
            self._tick_host = mapped_host
            self._tick_id = mapped_host.add_tick_callback(self._on_frame_tick)
        else:
            self._timeout_id = GLib.timeout_add(16, self._on_timeout_tick)

    def _stop_clock(self) -> None:
        if self._tick_id and self._tick_host is not None:
            try:
                self._tick_host.remove_tick_callback(self._tick_id)
            except Exception:
                pass
        self._tick_id = 0
        self._tick_host = None
        if self._timeout_id:
            GLib.source_remove(self._timeout_id)
            self._timeout_id = 0

    def _stop_clock_if_idle(self) -> None:
        if not self.field_tasks and not self._value_tasks:
            self._stop_clock()

    def _on_frame_tick(self, _widget: Gtk.Widget, _clock: object) -> bool:
        self._tick()
        if not self.field_tasks and not self._value_tasks:
            self._tick_id = 0
            self._tick_host = None
            return False
        return True

    def _on_timeout_tick(self) -> bool:
        # Promote to VSync frame clock once an overlay is mapped
        mapped_host = next((ov for ov in self._overlays if ov.get_mapped()), None)
        self._tick()
        if not self.field_tasks and not self._value_tasks:
            self._timeout_id = 0
            return False
        if mapped_host is not None:
            self._timeout_id = 0
            self._tick_host = mapped_host
            self._tick_id = mapped_host.add_tick_callback(self._on_frame_tick)
            return False
        return True

    def _tick(self) -> None:
        now = _now_s()

        # 1. Advance value animations (reflow, scroll, restore expand)
        if self._value_tasks:
            completed_v: list[_ValueAnimationTask] = []
            remaining_v: list[_ValueAnimationTask] = []
            for task in self._value_tasks:
                raw = max(0.0, min(1.0, (now - task.start_time_s) / max(0.001, task.duration_s)))
                eased = task.curve.evaluate(raw)
                task.on_update(eased)
                if raw >= 1.0:
                    completed_v.append(task)
                else:
                    remaining_v.append(task)
            self._value_tasks = remaining_v
            for task in completed_v:
                task.on_finish()

        # 2. Advance particle fields (dissolve waits for BOTH hold AND all tail particles!)
        if self.field_tasks:
            completed_f: list[V15ParticleFieldTask] = []
            active_f: list[V15ParticleFieldTask] = []
            for task in self.field_tasks:
                elapsed = now - task.start_time_s
                if task.kind == "dissolve":
                    if not task.particles_enabled:
                        done = elapsed >= task.hold_duration_s
                    else:
                        tail_done = all(elapsed >= (p.start_delay + p.life) for p in task.particles)
                        done = elapsed >= task.hold_duration_s and tail_done
                else:
                    done = elapsed >= task.hold_duration_s

                if done or task.anchor_provider() is None:
                    completed_f.append(task)
                else:
                    active_f.append(task)
            self.field_tasks = active_f
            self._redraw_overlays()

            for task in completed_f:
                if not task.is_finished:
                    task.is_finished = True
                    task.on_finished()

    def _redraw_overlays(self) -> None:
        for ov in list(self._overlays):
            if ov.get_mapped():
                ov.queue_draw()

    @staticmethod
    def _palette_for(category: LogicalCategory, swatch_color: Optional[ColorRGBA]) -> tuple[ColorRGBA, ...]:
        if category == LogicalCategory.COLOR and swatch_color is not None:
            return (swatch_color, swatch_color, V15Color.hex("#d9edff"), V15Color.hex("#ffffff"))
        if category == LogicalCategory.CODE:
            return V15Tokens.Particles.FALLBACK_PALETTE_CODE
        if category == LogicalCategory.IMAGE:
            return V15Tokens.Particles.FALLBACK_PALETTE_IMAGE
        if category == LogicalCategory.LINK:
            return V15Tokens.Particles.FALLBACK_PALETTE_LINK
        return V15Tokens.Particles.FALLBACK_PALETTE_DEFAULT


class V15OrbitParticlesOverlayWidget(Gtk.Widget):
    """Per-viewport transparent overlay drawing active dissolve/capture ghosts & soft dust."""

    def __init__(self) -> None:
        super().__init__()
        self.set_hexpand(True)
        self.set_vexpand(True)
        self.set_can_target(False)
        self.set_focusable(False)

        self._engine: Optional[V15OrbitParticleEngine] = None
        self.rail_range_lower: float = 0.0
        self.rail_origin_offset_x: float = 0.0

    def attach_engine(self, engine: V15OrbitParticleEngine) -> None:
        self._engine = engine
        engine.attach_overlay(self)

    def detach_engine(self) -> None:
        if self._engine is not None:
            self._engine.detach_overlay(self)
            self._engine = None

    def do_dispose(self) -> None:
        self.detach_engine()
        Gtk.Widget.do_dispose(self)

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        engine = self._engine
        if engine is None or not engine.field_tasks:
            return
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 1.0 or h < 1.0:
            return

        now = _now_s()
        for task in engine.field_tasks:
            grect = task.anchor_provider()
            if grect is None:
                continue
            local = V15Rect(
                x=self.rail_origin_offset_x + (grect.x - self.rail_range_lower),
                y=grect.y,
                width=grect.width,
                height=grect.height,
            )
            if local.max_x < -120.0 or local.x > w + 120.0:
                continue
            if task.kind == "dissolve":
                self._draw_dissolve(snapshot, task, local, now, w, h)
            else:
                self._draw_capture(snapshot, task, local, now, w, h)

    def _draw_dissolve(
        self,
        snapshot: Gtk.Snapshot,
        task: V15ParticleFieldTask,
        local: V15Rect,
        now: float,
        vw: float,
        vh: float,
    ) -> None:
        elapsed = max(0.0, now - task.start_time_s)
        hold = max(0.001, task.hold_duration_s)
        p_tok = V15Tokens.Particles

        # 1. Card ghost deconstruction
        if task.snapshot is not None:
            if not task.particles_enabled:
                t = min(1.0, elapsed / hold)
                scale = 1.0 - 0.045 * t
                dw = local.width * scale
                dh = local.height * scale
                dx = local.mid_x - dw * 0.5
                dy = local.mid_y - dh * 0.5 + 6.0 * t
                rr = make_rounded_rect(dx, dy, dw, dh, V15Tokens.Card.CORNER_RADIUS)
                snapshot.push_opacity(max(0.0, 1.0 - t))
                snapshot.push_rounded_clip(rr)
                snapshot.append_texture(task.snapshot.texture, Graphene.Rect().init(dx, dy, dw, dh))
                snapshot.pop()
                snapshot.pop()
            else:
                raw_front = ((elapsed - p_tok.DISSOLVE_FRONT_START_DELAY) / p_tok.DISSOLVE_FRONT_DURATION) * 1.30 - 0.19
                front = max(-0.13, min(1.15, raw_front))
                ghost_alpha = 1.0 - 0.18 * min(1.0, elapsed / p_tok.DISSOLVE_FRONT_DURATION)
                if front < 1.14 and ghost_alpha > 0.01:
                    self._draw_feathered_ghost(
                        snapshot,
                        task.snapshot.texture,
                        local,
                        angle_deg=p_tok.DISSOLVE_MASK_ANGLE_DEGREES,
                        front=front,
                        band_half=0.23,
                        s1=-0.09,
                        a1=0.18,
                        s2=0.08,
                        a2=0.66,
                        opacity=ghost_alpha,
                    )

        # 2. Cotton-dust particles (peak alpha 0.58, life 320..500ms)
        if not task.particles_enabled:
            return
        clip_x = self.rail_origin_offset_x
        snapshot.push_clip(Graphene.Rect().init(clip_x, 0.0, max(1.0, vw - clip_x), vh))
        cache = V15SoftSpriteCache.shared()
        for p in task.particles:
            f = (elapsed - p.start_delay) / max(0.001, p.life)
            if f <= 0.0 or f >= 1.0:
                continue
            k = f * f * (3.0 - 2.0 * f)
            curl = math.sin(f * math.pi) * 5.0
            px = local.x + p.u * local.width + p.dx * k + math.sin(p.seed + f * 3.0) * curl
            py = local.y + p.v * local.height + p.dy * k + math.cos(p.seed + f * 3.0) * curl
            alpha = math.pow(math.sin(math.pi * f), 1.25) * p_tok.DISSOLVE_PEAK_ALPHA
            if alpha <= 0.005:
                continue
            sz = p.base_size * (1.0 - 0.35 * f) * 8.0
            sprite = cache.sprite(p.color, task.glow_enabled)
            snapshot.push_opacity(alpha)
            snapshot.append_texture(sprite, Graphene.Rect().init(px - sz * 0.5, py - sz * 0.5, sz, sz))
            snapshot.pop()
        snapshot.pop()

    def _draw_capture(
        self,
        snapshot: Gtk.Snapshot,
        task: V15ParticleFieldTask,
        local: V15Rect,
        now: float,
        vw: float,
        vh: float,
    ) -> None:
        elapsed = max(0.0, now - task.start_time_s)
        t = max(0.0, min(1.0, elapsed / max(0.001, task.hold_duration_s)))
        q = 1.0 - t
        p_tok = V15Tokens.Particles

        # 1. Reverse revealing card ghost (`138deg` wide feather)
        if task.snapshot is not None:
            front = max(-0.20, min(1.20, (q - 0.08) / 0.72))
            ghost_alpha = 1.0 - max(0.0, (q - 0.78) / 0.22)
            if ghost_alpha > 0.01:
                self._draw_feathered_ghost(
                    snapshot,
                    task.snapshot.texture,
                    local,
                    angle_deg=p_tok.CAPTURE_MASK_ANGLE_DEGREES,
                    front=front,
                    band_half=0.25,
                    s1=-0.08,
                    a1=0.30,
                    s2=0.10,
                    a2=0.72,
                    opacity=ghost_alpha,
                )

        # 2. Converging cotton-light particles
        clip_x = self.rail_origin_offset_x
        snapshot.push_clip(Graphene.Rect().init(clip_x, 0.0, max(1.0, vw - clip_x), vh))
        cache = V15SoftSpriteCache.shared()
        for p in task.particles:
            f = (q - p.phase * 0.47) / 0.53
            if f <= 0.0 or f >= 1.0:
                continue
            ease = 1.0 - (1.0 - f) * (1.0 - f)
            curl = math.sin(f * math.pi) * 12.0
            px = local.x + p.u * local.width + p.dx * ease + math.sin(p.seed + f * 4.0) * curl
            py = local.y + p.v * local.height + p.dy * ease + math.cos(p.seed + f * 4.0) * curl
            alpha = math.pow(math.sin(math.pi * f), 1.25) * p_tok.CAPTURE_PEAK_ALPHA
            if alpha <= 0.005:
                continue
            sz = p.base_size * (1.0 - 0.35 * f) * 8.0
            sprite = cache.sprite(p.color, task.glow_enabled)
            snapshot.push_opacity(alpha)
            snapshot.append_texture(sprite, Graphene.Rect().init(px - sz * 0.5, py - sz * 0.5, sz, sz))
            snapshot.pop()
        snapshot.pop()

    @staticmethod
    def _draw_feathered_ghost(
        snapshot: Gtk.Snapshot,
        texture: Gdk.Texture,
        rect: V15Rect,
        angle_deg: float,
        front: float,
        band_half: float,
        s1: float,
        a1: float,
        s2: float,
        a2: float,
        opacity: float,
    ) -> None:
        if rect.width <= 1.0 or rect.height <= 1.0:
            return
        g_rect = Graphene.Rect().init(rect.x, rect.y, rect.width, rect.height)
        rr = make_rounded_rect(rect.x, rect.y, rect.width, rect.height, V15Tokens.Card.CORNER_RADIUS)

        p0, p1 = css_gradient_points(angle_deg, rect.width, rect.height)
        start_pt = Graphene.Point().init(rect.x + p0.x, rect.y + p0.y)
        end_pt = Graphene.Point().init(rect.x + p1.x, rect.y + p1.y)

        l0 = max(0.0, min(1.0, front - band_half))
        l1 = max(l0, min(1.0, front + s1))
        l2 = max(l1, min(1.0, front + s2))
        l3 = max(l2, min(1.0, front + band_half))

        snapshot.push_opacity(max(0.0, min(1.0, opacity)))
        snapshot.push_rounded_clip(rr)
        snapshot.push_mask(Gsk.MaskMode.ALPHA)
        # Mask gradient (alpha channel drives visibility of the source texture)
        snapshot.append_linear_gradient(
            g_rect,
            start_pt,
            end_pt,
            [
                make_gsk_stop(l0, ColorRGBA(1.0, 1.0, 1.0, 0.0)),
                make_gsk_stop(l1, ColorRGBA(1.0, 1.0, 1.0, a1)),
                make_gsk_stop(l2, ColorRGBA(1.0, 1.0, 1.0, a2)),
                make_gsk_stop(l3, ColorRGBA(1.0, 1.0, 1.0, 1.0)),
            ],
        )
        snapshot.pop()  # end mask node; now push masked source
        snapshot.append_texture(texture, g_rect)
        snapshot.pop()  # end mask container
        snapshot.pop()  # end rounded clip
        snapshot.pop()  # end opacity


class V15OrbitAmbientParticlesWidget(Gtk.Widget):
    """Gentle floating optical cotton-light dust behind cards (z-index: 0, ~30fps when visible)."""

    def __init__(self) -> None:
        super().__init__()
        self.set_hexpand(True)
        self.set_vexpand(True)
        self.set_can_target(False)
        self.set_focusable(False)

        self._specks: list[tuple[float, float, float, float, float]] = [
            (
                random.random(),
                random.random(),
                0.6 + random.random() * 0.9,
                random.random() * (2.0 * math.pi),
                0.25 + random.random() * 0.60,
            )
            for _ in range(64)
        ]
        self._glow_enabled = True
        self._active = False
        self._particles_enabled = True
        self._timer_id = 0
        self.left_clip_x: float = 0.0

    def set_active(self, active: bool, particles_enabled: bool, glow_enabled: bool) -> None:
        self._active = bool(active)
        self._particles_enabled = bool(particles_enabled)
        self._glow_enabled = bool(glow_enabled)
        visible = self._active and self._particles_enabled
        self.set_visible(visible)
        if visible and V15Motion.is_enabled():
            self._ensure_timer()
        else:
            self._stop_timer()
            if visible:
                self.queue_draw()

    def stop(self) -> None:
        self._active = False
        self._stop_timer()

    def _ensure_timer(self) -> None:
        if self._timer_id or not self.get_mapped():
            return
        # Run passive background dust at PRIORITY_LOW (~20fps) so it never starves
        # GTK input, async HTTP/SSE completions, or software-rendered compositors.
        self._timer_id = GLib.timeout_add(48, self._on_ambient_timer, priority=GLib.PRIORITY_LOW)

    def _stop_timer(self) -> None:
        if self._timer_id:
            try:
                GLib.source_remove(self._timer_id)
            except Exception:
                pass
            self._timer_id = 0

    def do_map(self) -> None:
        Gtk.Widget.do_map(self)
        if self._active and self._particles_enabled and V15Motion.is_enabled():
            self._ensure_timer()

    def do_unmap(self) -> None:
        self._stop_timer()
        Gtk.Widget.do_unmap(self)

    def _on_ambient_timer(self) -> bool:
        if not (self._active and self._particles_enabled and V15Motion.is_enabled() and self.get_mapped()):
            self._timer_id = 0
            return False
        self.queue_draw()
        return True

    def do_snapshot(self, snapshot: Gtk.Snapshot) -> None:
        if not self.get_visible():
            return
        w = float(self.get_width())
        h = float(self.get_height())
        if w < 2.0 or h < 2.0:
            return
        tm = _now_s() if V15Motion.is_enabled() else 0.0
        count = min(len(self._specks), max(12, int(w / 12.0)))
        sprite = V15SoftSpriteCache.shared().sprite(V15Color.hex("#effbff"), self._glow_enabled)

        clip_x = max(0.0, self.left_clip_x)
        if clip_x > 0.5:
            snapshot.push_clip(Graphene.Rect().init(clip_x, 0.0, max(1.0, w - clip_x), h))
        for i in range(count):
            px0, py0, radius, phase, speed = self._specks[i]
            rx = (px0 + tm * speed * 0.003) % 1.0
            x = rx * w
            y = (py0 + 0.055 * math.sin(tm * 0.5 + phase)) * h
            wave = 0.5 + 0.5 * math.sin(tm * speed + phase)
            alpha = 0.11 + 0.28 * wave * wave
            sz = radius * 5.2
            snapshot.push_opacity(alpha)
            snapshot.append_texture(sprite, Graphene.Rect().init(x - sz * 0.5, y - sz * 0.5, sz, sz))
            snapshot.pop()
        if clip_x > 0.5:
            snapshot.pop()
