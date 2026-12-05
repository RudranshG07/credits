"use strict";
// Scattered text field: a damaged-printout of the section's text, one particle per character.
// Characters near the cursor are pushed away, spring home and flash neon.
(function () {
  const FINE = matchMedia("(pointer: fine)").matches;
  const REDUCED = matchMedia("(prefers-reduced-motion: reduce)").matches;
  const RADIUS = 150, SPRING = 0.05, DAMP = 0.84;

  function rng(seed) {
    let a = seed >>> 0;
    return () => {
      a = (a + 0x6d2b79f5) >>> 0;
      let t = a;
      t = Math.imul(t ^ (t >>> 15), t | 1);
      t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
      return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
    };
  }

  class Field {
    constructor(el, seed, text) {
      this.el = el;
      this.seed = seed;
      this.text = text;
      this.canvas = document.createElement("canvas");
      el.append(this.canvas);
      this.ctx = this.canvas.getContext("2d");
      this.parts = [];
      this.mouse = null;
      this.shock = null;
      this.awake = false;
      this.visible = true;
      new ResizeObserver(() => this.layout()).observe(el);
      new IntersectionObserver((es) => {
        this.visible = es[0].isIntersecting;
        if (this.visible) this.wake();
      }).observe(el);
      if (FINE && !REDUCED) {
        addEventListener("pointermove", (e) => this.point(e), { passive: true });
        addEventListener("pointerdown", (e) => {
          this.point(e);
          if (this.mouse) this.shock = { x: this.mouse.x, y: this.mouse.y, life: 1 };
          this.wake();
        }, { passive: true });
        document.addEventListener("pointerleave", () => { this.mouse = null; this.wake(); });
      }
    }

    setText(text) {
      this.text = text;
      this.layout();
    }

    point(e) {
      const r = this.canvas.getBoundingClientRect();
      const x = e.clientX - r.left, y = e.clientY - r.top;
      const inside = x > -RADIUS && y > -RADIUS && x < r.width + RADIUS && y < r.height + RADIUS;
      this.mouse = inside ? { x, y } : null;
      if (inside) this.wake();
    }

    layout() {
      const w = this.el.clientWidth, h = this.el.clientHeight;
      if (!w || !h) return;
      const dpr = Math.min(devicePixelRatio || 1, 1.5);
      this.w = w; this.h = h; this.dpr = dpr;
      this.canvas.width = Math.round(w * dpr);
      this.canvas.height = Math.round(h * dpr);
      const ctx = this.ctx;
      const fs = parseFloat(getComputedStyle(document.documentElement).fontSize) * 0.78;
      this.font = `400 ${fs}px "IBM Plex Mono", ui-monospace, Menlo, monospace`;
      ctx.font = this.font;
      const cw = ctx.measureText("M").width || fs * 0.6;
      const lh = fs * 1.75;
      const pad = parseFloat(getComputedStyle(this.el).paddingLeft) || 16;
      const cols = w < 760 ? 2 : 4;
      const gap = 32;
      const colW = (w - pad * 2 - gap * (cols - 1)) / cols;
      const per = Math.max(8, Math.floor(colW / cw));
      const rows = Math.floor((h - lh) / lh);
      const R = rng(this.seed);
      const src = (this.text || "").replace(/\s+/g, " ").trim().toUpperCase() + "  ";
      let k = Math.floor(R() * src.length);
      const next = () => src[k++ % src.length];

      const parts = [];
      for (let c = 0; c < cols; c++) {
        const x0 = pad + c * (colW + gap);
        for (let r = 0; r < rows; r++) {
          const y = lh * (r + 1);
          if (R() < 0.08) continue; // blank line
          let len = Math.floor(per * (0.55 + 0.45 * R()));
          if (R() < 0.1) len = Math.floor(len * (0.2 + 0.4 * R())); // truncated
          let col = R() < 0.3 ? Math.floor(R() * 8) : 0;
          while (col < len) {
            if (R() < 0.025) { col += 6 + Math.floor(R() * 13); continue; } // mid-line gap
            const ch = next();
            if (R() < 0.035) { col++; continue; } // dropped character
            if (ch !== " ") parts.push({ ch, hx: x0 + col * cw, hy: y, x: x0 + col * cw, y, vx: 0, vy: 0 });
            col++;
          }
        }
      }
      this.parts = parts;
      this.draw();
    }

    wake() {
      if (this.awake || !this.visible || !FINE || REDUCED) return;
      this.awake = true;
      requestAnimationFrame(() => this.step());
    }

    step() {
      const m = this.mouse, s = this.shock;
      let moving = false;
      for (const p of this.parts) {
        let fx = 0, fy = 0;
        if (m) {
          const dx = p.x - m.x, dy = p.y - m.y, d2 = dx * dx + dy * dy;
          if (d2 < RADIUS * RADIUS && d2 > 0.01) {
            const d = Math.sqrt(d2), f = (1 - d / RADIUS) ** 2 * 4.2;
            fx += (dx / d) * f; fy += (dy / d) * f;
          }
        }
        if (s) {
          const R2 = RADIUS * 2.2, dx = p.x - s.x, dy = p.y - s.y, d2 = dx * dx + dy * dy;
          if (d2 < R2 * R2 && d2 > 0.01) {
            const d = Math.sqrt(d2), f = (1 - d / R2) ** 2 * 21 * s.life;
            fx += (dx / d) * f; fy += (dy / d) * f;
          }
        }
        p.vx = (p.vx + fx + (p.hx - p.x) * SPRING) * DAMP;
        p.vy = (p.vy + fy + (p.hy - p.y) * SPRING) * DAMP;
        p.x += p.vx; p.y += p.vy;
        if (Math.abs(p.vx) + Math.abs(p.vy) > 0.02 || Math.abs(p.x - p.hx) + Math.abs(p.y - p.hy) > 0.3) moving = true;
        else { p.x = p.hx; p.y = p.hy; }
      }
      if (s) { s.life *= 0.82; if (s.life < 0.03) this.shock = null; }
      this.draw();
      if ((moving || this.shock || m) && this.visible) requestAnimationFrame(() => this.step());
      else this.awake = false;
    }

    draw() {
      const { ctx, dpr } = this;
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      ctx.clearRect(0, 0, this.w, this.h);
      ctx.font = this.font;
      // Only paint what is on screen; the hero field is several screens tall.
      const r = this.canvas.getBoundingClientRect();
      const top = -r.top - 40, bottom = top + innerHeight + 80;
      const buckets = ["rgba(241,241,238,.17)", "rgba(241,241,238,.45)", "rgba(0,255,31,.65)", "#00ff1f"];
      for (let b = 0; b < 4; b++) {
        ctx.fillStyle = buckets[b];
        for (const p of this.parts) {
          if (p.y < top || p.y > bottom) continue;
          const d = Math.abs(p.x - p.hx) + Math.abs(p.y - p.hy);
          const level = d < 1.5 ? 0 : d < 8 ? 1 : d < 20 ? 2 : 3;
          if (level === b) ctx.fillText(p.ch, p.x, p.y);
        }
      }
    }
  }

  window.ScatterField = Field;
  // Repaint the visible slice of tall fields as the page scrolls.
  addEventListener("scroll", () => {
    for (const f of window.__fields || []) if (f.visible && !f.awake) f.draw();
  }, { passive: true });
})();
