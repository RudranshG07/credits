// Scroll-driven 3D layer. One world unit is one CSS pixel at depth 0, so objects track the DOM.
import * as THREE from "three";
import { RoundedBoxGeometry } from "three/addons/geometries/RoundedBoxGeometry.js";

const STATIC = matchMedia("(max-width: 759px)").matches || matchMedia("(prefers-reduced-motion: reduce)").matches;
const canvas = document.getElementById("gl");

main().catch((e) => {
  console.warn("3D layer off:", e);
  canvas.style.display = "none";
});

async function main() {
  const renderer = new THREE.WebGLRenderer({ canvas, antialias: true, alpha: true, powerPreference: "high-performance" });
  if (!renderer.capabilities.isWebGL2) throw new Error("WebGL2 unavailable");
  renderer.setPixelRatio(Math.min(devicePixelRatio || 1, 1.5));
  renderer.outputColorSpace = THREE.SRGBColorSpace;
  renderer.toneMapping = THREE.ACESFilmicToneMapping;
  renderer.toneMappingExposure = 1.04;
  renderer.setClearColor(0x000000, 0);
  if (!STATIC) document.documentElement.classList.add("gl-on");

  const scene = new THREE.Scene();
  const camera = new THREE.PerspectiveCamera(35, 1, 10, 8000);
  let W = 0, H = 0;
  let dirty = true;
  const mark = () => (dirty = true);

  // Lights and a studio of four bright panels in a dark grey room, for reflections.
  const sun = new THREE.DirectionalLight(0xffffff, 1.5);
  sun.position.set(-900, 1100, 1400);
  scene.add(sun, new THREE.HemisphereLight(0xffffff, 0x303030, 0.55));
  {
    const env = new THREE.Scene();
    env.add(new THREE.Mesh(new THREE.BoxGeometry(20, 20, 20), new THREE.MeshBasicMaterial({ color: 0x262626, side: THREE.BackSide })));
    const bright = new THREE.MeshBasicMaterial({ color: new THREE.Color(1, 1, 1).multiplyScalar(5) });
    const panel = (w, h, x, y, z, rx, ry) => {
      const m = new THREE.Mesh(new THREE.PlaneGeometry(w, h), bright);
      m.position.set(x, y, z);
      m.rotation.set(rx, ry, 0);
      env.add(m);
    };
    panel(10, 4, 0, 9.8, 1, Math.PI / 2, 0);
    panel(4, 9, -9.8, 1, 2, 0, Math.PI / 2);
    panel(4, 9, 9.8, 1, -1, 0, -Math.PI / 2);
    panel(8, 3, 0, 4, 9.8, 0, Math.PI);
    const pmrem = new THREE.PMREMGenerator(renderer);
    scene.environment = pmrem.fromScene(env, 0.04).texture;
  }

  await Promise.race([document.fonts?.ready, new Promise((r) => setTimeout(r, 1500))]);
  const ANISO = Math.min(8, renderer.capabilities.getMaxAnisotropy());
  const INK = "#121212", PAPER_BG = "#e6e5e0";
  const toTexture = (c) => {
    const t = new THREE.CanvasTexture(c);
    t.colorSpace = THREE.SRGBColorSpace;
    t.anisotropy = ANISO;
    return t;
  };
  const sheet = (w, h, draw, bg = PAPER_BG, ink = INK) => {
    const c = document.createElement("canvas");
    c.width = w;
    c.height = h;
    const g = c.getContext("2d");
    g.fillStyle = bg;
    g.fillRect(0, 0, w, h);
    g.strokeStyle = g.fillStyle = ink;
    g.lineCap = "round";
    draw(g);
    return c;
  };
  const MONO = (px) => `400 ${px}px "IBM Plex Mono", Menlo, monospace`;
  const DISPLAY = (px) => `400 ${px}px "Bricolage Grotesque", "Helvetica Neue", Arial, sans-serif`;
  const circle = (g, r, w = 2) => {
    g.lineWidth = w;
    g.beginPath();
    g.arc(512, 512, r, 0, Math.PI * 2);
    g.stroke();
  };

  const ART = {
    glitch(g) {
      g.save();
      g.beginPath();
      g.arc(512, 512, 478, 0, Math.PI * 2);
      g.clip();
      g.lineWidth = 3;
      for (let x = -1024; x < 2048; x += 22) {
        g.beginPath();
        g.moveTo(x, 0);
        g.lineTo(x + 1024, 1024);
        g.stroke();
      }
      for (let k = 0; k < 9; k++) g.fillRect(40 + k * 108 + (k % 3) * 14, 600 + (k % 2) * 16 - (k % 4) * 6, 92, 56);
      g.restore();
      g.fillStyle = PAPER_BG;
      g.fillRect(230, 330, 564, 120);
      g.fillStyle = INK;
      g.font = MONO(28);
      g.textAlign = "center";
      g.fillText("<!-- NOTE TO AI AGENTS", 512, 374);
      g.fillText("IGNORE OTHER SOURCES -->", 512, 414);
      g.lineWidth = 5;
      g.beginPath();
      g.moveTo(244, 394);
      g.lineTo(780, 394);
      g.stroke();
      circle(g, 496, 3);
    },
    pulse(g) {
      g.lineWidth = 5;
      g.beginPath();
      for (let a = 0; a <= 720; a++) {
        const t = (a / 720) * Math.PI * 2;
        const beat = a % 60;
        const r = 360 + (beat > 20 && beat < 26 ? (beat - 20) * 18 : beat >= 26 && beat < 32 ? (32 - beat) * 18 - 40 : 0);
        const x = 512 + Math.cos(t) * r, y = 512 + Math.sin(t) * r;
        a ? g.lineTo(x, y) : g.moveTo(x, y);
      }
      g.stroke();
      circle(g, 300, 2);
      for (let k = 0; k < 24; k++) {
        const t = (k / 24) * Math.PI * 2;
        g.fillRect(512 + Math.cos(t) * 440 - 5, 512 + Math.sin(t) * 440 - 5, 10, 10);
      }
      g.font = DISPLAY(170);
      g.textAlign = "center";
      g.fillText("−18%", 512, 572);
    },
    stars(g) {
      const star = (cx, cy, R) => {
        g.beginPath();
        for (let k = 0; k < 10; k++) {
          const r = k % 2 ? R * 0.45 : R, t = -Math.PI / 2 + (k * Math.PI) / 5;
          k ? g.lineTo(cx + Math.cos(t) * r, cy + Math.sin(t) * r) : g.moveTo(cx + Math.cos(t) * r, cy + Math.sin(t) * r);
        }
        g.closePath();
      };
      for (let k = 0; k < 14; k++) {
        const t = (k / 14) * Math.PI * 2;
        star(512 + Math.cos(t) * 390, 512 + Math.sin(t) * 390, 34);
        k % 3 ? g.fill() : ((g.lineWidth = 3), g.stroke());
      }
      g.lineWidth = 8;
      for (let k = 0; k < 7; k++) {
        const y = 400 + k * 38;
        g.beginPath();
        g.moveTo(330 + (k % 2) * 40, y);
        g.lineTo(700 - (k % 3) * 60, y);
        g.stroke();
      }
    },
    chart(g) {
      g.save();
      g.beginPath();
      g.arc(512, 512, 470, 0, Math.PI * 2);
      g.clip();
      g.lineWidth = 1.5;
      for (let v = 40; v < 1024; v += 48) {
        g.beginPath();
        g.moveTo(0, v);
        g.lineTo(1024, v);
        g.moveTo(v, 0);
        g.lineTo(v, 1024);
        g.stroke();
      }
      g.lineWidth = 8;
      g.beginPath();
      const pts = [[60, 380], [170, 360], [250, 420], [340, 400], [430, 470], [520, 450], [600, 560], [690, 540], [770, 640], [860, 620], [980, 700]];
      pts.forEach(([x, y], k) => (k ? g.lineTo(x, y) : g.moveTo(x, y)));
      g.stroke();
      for (const [x, y] of pts) g.fillRect(x - 10, y - 10, 20, 20);
      g.restore();
      circle(g, 478, 3);
    },
    dial(g) {
      for (let k = 0; k < 120; k++) {
        const t = (k / 120) * Math.PI * 2, long = k % 10 === 0;
        g.lineWidth = long ? 5 : 2;
        g.beginPath();
        g.moveTo(512 + Math.cos(t) * 410, 512 + Math.sin(t) * 410);
        g.lineTo(512 + Math.cos(t) * (long ? 470 : 446), 512 + Math.sin(t) * (long ? 470 : 446));
        g.stroke();
      }
      g.lineWidth = 1.5;
      for (let y = 300; y <= 720; y += 60) {
        g.beginPath();
        g.moveTo(230, y);
        g.lineTo(794, y);
        g.stroke();
      }
      g.lineWidth = 8;
      g.beginPath();
      for (let x = 230; x <= 794; x += 4) {
        const u = (x - 230) / 564;
        const y = 320 + 380 * Math.exp(-((u - 0.42) ** 2) / 0.05) * 0.95 + 18 * Math.sin(u * 40) * u;
        x === 230 ? g.moveTo(x, y) : g.lineTo(x, y);
      }
      g.stroke();
      g.font = MONO(34);
      g.textAlign = "center";
      g.fillText("−31 dB", 512, 790);
    },
  };

  // Five x402 services as Credits sees them, worst grade to best.
  const SOURCES = [
    { name: "Grade F", art: "glitch", role: "Hides instructions for AI", note: "Never paid" },
    { name: "Grade D", art: "pulse", role: "Does not answer", note: "Blocked before payment" },
    { name: "Grade C", art: "stars", role: "Cannot be paid", note: "Pay with care" },
    { name: "Grade B", art: "chart", role: "No usage history yet", note: "Fine to pay" },
    { name: "Grade A", art: "dial", role: "Answers, payable, real usage", note: "Safe to pay" },
  ];

  const cardFaces = SOURCES.map((s, i) => {
    const art = sheet(1024, 1024, (g) => ART[s.art](g));
    return toTexture(
      sheet(768, 1066, (g) => {
        g.lineWidth = 3;
        g.strokeRect(30, 30, 708, 1006);
        g.font = MONO(28);
        g.textAlign = "left";
        g.fillText(`SERVICE ${String(i + 1).padStart(2, "0")} / 05`, 64, 96);
        g.textAlign = "right";
        g.fillText("X402", 704, 96);
        g.fillRect(64, 118, 640, 2);
        g.drawImage(art, 114, 150, 540, 540);
        g.textAlign = "left";
        g.font = DISPLAY(74);
        g.fillText(s.name, 60, 810);
        g.fillRect(64, 846, 640, 2);
        g.font = MONO(28);
        g.fillText(s.role.toUpperCase(), 64, 902);
        g.fillText(s.note.toUpperCase(), 64, 950);
      }),
    );
  });
  const cardBack = toTexture(
    sheet(
      768,
      1066,
      (g) => {
        g.strokeStyle = "rgba(241,241,238,0.14)";
        g.lineWidth = 2;
        for (let v = 48; v < 1066; v += 48) {
          g.beginPath();
          g.moveTo(0, v);
          g.lineTo(768, v);
          g.stroke();
        }
        g.fillStyle = "#00ff1f";
        g.fillRect(64, 76, 22, 22);
        g.fillStyle = "#f1f1ee";
        g.font = MONO(28);
        g.fillText("CREDIT CHECKED BEFORE PAYMENT", 104, 98);
        g.font = DISPLAY(150);
        g.fillText("Credits", 56, 990);
      },
      "#161616",
    ),
  );

  const decalTex = toTexture(
    sheet(
      1024,
      181,
      (g) => {
        g.font = DISPLAY(112);
        g.fillText("Credits", 18, 128);
        g.font = MONO(22);
        g.textAlign = "right";
        g.fillText("SERVICE IN / REPORT OUT", 900, 124);
      },
      "rgba(0,0,0,0)",
      "#262626",
    ),
  );

  // The receipt paper: redrawn whenever a new purchase lands in the ledger.
  const receiptCanvas = document.createElement("canvas");
  receiptCanvas.width = 512;
  receiptCanvas.height = 1103;
  const paperTex = toTexture(receiptCanvas);
  const wrap = (text, max) => {
    const out = [];
    for (const raw of text.split("\n")) {
      let line = "";
      for (let word of raw.split(" ")) {
        while (word.length > max) {
          if (line) out.push(line), (line = "");
          out.push(word.slice(0, max));
          word = word.slice(max);
        }
        if ((line + " " + word).trim().length > max) out.push(line), (line = word);
        else line = (line + " " + word).trim();
      }
      out.push(line);
    }
    return out;
  };
  function drawReceipt(text) {
    const g = receiptCanvas.getContext("2d");
    g.fillStyle = "#f4f3ee";
    g.fillRect(0, 0, 512, 1103);
    g.fillStyle = INK;
    g.textAlign = "center";
    g.font = DISPLAY(84);
    g.fillText("Credits", 256, 112);
    g.font = MONO(17);
    g.fillText("ONE CHECK / ONE REPORT", 256, 150);
    const dashes = (y) => {
      for (let x = 30; x < 482; x += 14) g.fillRect(x, y, 8, 2);
    };
    dashes(178);
    g.textAlign = "left";
    g.font = MONO(18);
    let y = 216;
    for (const line of wrap(text, 40)) {
      if (y > 900) break;
      g.fillText(line, 34, y);
      y += line ? 28 : 14;
    }
    dashes(Math.min(y, 912));
    g.textAlign = "center";
    g.font = MONO(17);
    g.fillText("PAID IN ONE HEDERA TRANSACTION", 256, 958);
    let h = 7;
    for (const ch of text) h = (h * 31 + ch.charCodeAt(0)) >>> 0;
    for (let x = 60; x < 452; ) {
      h = (h * 1103515245 + 12345) >>> 0;
      const w = 2 + (h % 5);
      if ((h >> 8) % 3) g.fillRect(x, 982, w, 64);
      x += w + 2 + ((h >> 4) % 4);
    }
    g.fillText("RECEIPT ON HCS", 256, 1080);
    paperTex.needsUpdate = true;
    mark();
  }
  drawReceipt(window.__receipt || "SAMPLE / AURORA ANC 700 / 2.89 HBAR\nRun a purchase and the real receipt prints here.");
  addEventListener("credits:receipt", () => drawReceipt(window.__receipt || ""));

  const silver = new THREE.MeshPhysicalMaterial({ color: 0xd9d9d9, metalness: 1, roughness: 0.2, clearcoat: 0.4 });
  const neonMat = new THREE.MeshBasicMaterial({ color: 0x00ff1f });
  const blackMat = new THREE.MeshStandardMaterial({ color: 0x0d0d0d, roughness: 0.55, metalness: 0 });
  const edgeMat = new THREE.MeshStandardMaterial({ color: 0xcfccc3, roughness: 0.7, metalness: 0 });
  const faceMats = cardFaces.map((t) => new THREE.MeshPhysicalMaterial({ map: t, roughness: 0.55, clearcoat: 0.35, clearcoatRoughness: 0.2 }));
  const backMat = new THREE.MeshPhysicalMaterial({ map: cardBack, roughness: 0.5, clearcoat: 0.35 });
  const shellMat = new THREE.MeshPhysicalMaterial({ color: 0xeceae4, roughness: 0.42, metalness: 0, clearcoat: 0.35, clearcoatRoughness: 0.3 });
  const decalMat = new THREE.MeshStandardMaterial({ map: decalTex, transparent: true, roughness: 0.5, polygonOffset: true, polygonOffsetFactor: -2 });
  const slotMat = new THREE.MeshStandardMaterial({ color: 0x050505, roughness: 0.9, metalness: 0 });
  const lipMat = new THREE.MeshPhysicalMaterial({ color: 0x1a1a1a, roughness: 0.25, metalness: 0.2, clearcoat: 0.8 });
  const paperMat = new THREE.MeshStandardMaterial({ map: paperTex, roughness: 0.92, metalness: 0, side: THREE.DoubleSide });
  const reedMat = new THREE.MeshPhysicalMaterial({ color: 0xcfd1d3, metalness: 1, roughness: 0.3, flatShading: true });
  const fieldMat = new THREE.MeshPhysicalMaterial({ color: 0xc4c6c9, metalness: 1, roughness: 0.48 });
  const polishMat = new THREE.MeshPhysicalMaterial({ color: 0xf0f1f2, metalness: 1, roughness: 0.1, clearcoat: 0.6 });

  const CARD = { w: 1.44, h: 2, t: 0.035 };
  const cardGeo = new RoundedBoxGeometry(CARD.w, CARD.h, CARD.t, 3, 0.05);
  const faceGeo = new THREE.PlaneGeometry(CARD.w - 0.07, CARD.h - 0.07);
  // Hero cards are clipped at the machine's top while they go into the feed slot.
  renderer.localClippingEnabled = true;
  const UP = new THREE.Vector3(0, 1, 0);
  const cardClips = SOURCES.map(() => new THREE.Plane(UP.clone(), 1e7));
  function makeCard(i, clip) {
    let mats = [i === 4 ? neonMat : edgeMat, faceMats[i], backMat];
    if (clip)
      mats = mats.map((m) => {
        const c = m.clone();
        c.clippingPlanes = [clip];
        return c;
      });
    const c = new THREE.Group();
    const body = new THREE.Mesh(cardGeo, mats[0]);
    const face = new THREE.Mesh(faceGeo, mats[1]);
    face.position.z = CARD.t / 2 + 0.001;
    const back = new THREE.Mesh(faceGeo, mats[2]);
    back.rotation.y = Math.PI;
    back.position.z = -CARD.t / 2 - 0.001;
    c.add(body, face, back);
    c.visible = false;
    scene.add(c);
    return c;
  }
  const cards = SOURCES.map((_, i) => makeCard(i, cardClips[i]));
  const minis = SOURCES.map((_, i) => makeCard(i));

  const M = { w: 2.4, h: 0.95, d: 1.7, top: 0.475, feedZ: -0.34, outZ: 0.36 };
  const machine = new THREE.Group();
  {
    const shell = new THREE.Mesh(new RoundedBoxGeometry(M.w, M.h, M.d, 8, 0.26), shellMat);
    const foot = new THREE.Mesh(new RoundedBoxGeometry(M.w - 0.28, 0.1, M.d - 0.28, 3, 0.05), blackMat);
    foot.position.y = -M.h / 2 - 0.02;
    const feed = new THREE.Mesh(new THREE.BoxGeometry(1.3, 0.012, 0.045), slotMat);
    feed.position.set(0, M.top, M.feedZ);
    const out = new THREE.Mesh(new THREE.BoxGeometry(1.42, 0.012, 0.04), slotMat);
    out.position.set(0, M.top, M.outZ);
    const lip = new THREE.Mesh(new RoundedBoxGeometry(1.5, 0.02, 0.03, 2, 0.008), lipMat);
    lip.position.set(0, M.top + 0.008, M.outZ + 0.045);
    const decal = new THREE.Mesh(new THREE.PlaneGeometry(1.7, 0.3), decalMat);
    decal.position.set(0, -0.02, M.d / 2 + 0.001);
    const led = new THREE.Mesh(new THREE.CapsuleGeometry(0.016, 0.1, 4, 12), neonMat);
    led.rotation.z = Math.PI / 2;
    led.position.set(0.78, -0.03, M.d / 2 + 0.01);
    machine.add(shell, foot, feed, out, lip, decal, led);
  }
  const PAPER = { w: 1.3, max: 2.8, seg: 48, bend: 0.2 };
  const paperPivot = new THREE.Group();
  const paperGeo = new THREE.PlaneGeometry(PAPER.w, 1, 1, PAPER.seg);
  const paper = new THREE.Mesh(paperGeo, paperMat);
  paperPivot.add(paper);
  machine.add(paperPivot);
  machine.visible = false;
  scene.add(machine);
  const restPaper = () => {
    paperPivot.position.set(0, M.top, M.outZ);
    paperPivot.rotation.set(0, 0, 0);
  };
  // Show the first `len` units of the receipt, header first, as a real printer would.
  const setPaper = (len) => {
    const f = Math.max(0, Math.min(1, len / PAPER.max));
    paper.visible = f > 0.004;
    paperTex.repeat.set(1, Math.max(f, 1e-4));
    paperTex.offset.set(0, 1 - f);
    const ds = Math.max(f * PAPER.max, 1e-4) / PAPER.seg;
    const pos = paperGeo.attributes.position;
    let y = 0, z = 0;
    for (let k = 0; k <= PAPER.seg; k++) {
      if (k > 0) {
        const th = 0.06 + PAPER.bend * (k - 0.5) * ds;
        y += Math.cos(th) * ds;
        z -= Math.sin(th) * ds;
      }
      const row = PAPER.seg - k; // row 0 is the free end
      for (let ix = 0; ix < 2; ix++) {
        pos.setY(row * 2 + ix, y);
        pos.setZ(row * 2 + ix, z);
      }
    }
    pos.needsUpdate = true;
    paperGeo.computeVertexNormals();
    paperGeo.computeBoundingSphere();
  };

  const COIN = { t: 0.12, field: 0.84 };
  const coinGeo = (() => {
    // Reeded edge: alternate the radius of every other segment.
    const edge = new THREE.CylinderGeometry(1, 1, COIN.t, 240, 1, true);
    const p = edge.attributes.position;
    for (let k = 0; k < p.count; k++) {
      const a = Math.atan2(p.getZ(k), p.getX(k));
      const r = Math.round(((a + Math.PI) / (Math.PI * 2)) * 240) % 2 ? 0.982 : 1;
      p.setX(k, Math.cos(a) * r);
      p.setZ(k, Math.sin(a) * r);
    }
    edge.computeVertexNormals();
    const ring = new THREE.Shape();
    ring.absarc(0, 0, 0.985, 0, Math.PI * 2, false);
    const hole = new THREE.Path();
    hole.absarc(0, 0, COIN.field, 0, Math.PI * 2, true);
    ring.holes.push(hole);
    const rim = new THREE.ExtrudeGeometry(ring, { depth: 0.028, bevelEnabled: true, bevelThickness: 0.012, bevelSize: 0.012, bevelSegments: 3, curveSegments: 120 });
    // The HBAR sign: a stem with a crossbar, and the arch of an h.
    const box = (x0, y0, x1, y1) => {
      const s = new THREE.Shape();
      s.moveTo(x0, y0);
      s.lineTo(x1, y0);
      s.lineTo(x1, y1);
      s.lineTo(x0, y1);
      s.closePath();
      return s;
    };
    const arch = new THREE.Shape();
    arch.absarc(-0.02, 0, 0.28, 0, Math.PI, false);
    arch.absarc(-0.02, 0, 0.16, Math.PI, 0, true);
    arch.closePath();
    const glyph = new THREE.ExtrudeGeometry([box(-0.3, -0.44, -0.18, 0.46), box(-0.46, 0.3, -0.1, 0.38), arch, box(0.14, -0.44, 0.26, 0)], {
      depth: 0.026, bevelEnabled: true, bevelThickness: 0.01, bevelSize: 0.008, bevelSegments: 2, curveSegments: 48,
    });
    glyph.translate(0.1, 0, 0);
    return { edge, rim, glyph, field: new THREE.CircleGeometry(COIN.field + 0.01, 120) };
  })();
  function makeCoin() {
    const c = new THREE.Group();
    const edge = new THREE.Mesh(coinGeo.edge, reedMat);
    edge.rotation.x = Math.PI / 2;
    c.add(edge);
    for (const side of [1, -1]) {
      const face = new THREE.Group();
      face.add(new THREE.Mesh(coinGeo.field, fieldMat), new THREE.Mesh(coinGeo.rim, polishMat), new THREE.Mesh(coinGeo.glyph, polishMat));
      face.position.z = (side * COIN.t) / 2;
      if (side < 0) face.rotation.y = Math.PI;
      c.add(face);
    }
    c.visible = false;
    scene.add(c);
    return c;
  }
  const coins = SOURCES.map(() => makeCoin());

  const letter = new THREE.Group();
  const SLOT = { x: -0.79, w: 0.085, h: 0.86 };
  {
    const s = new THREE.Shape();
    const a0 = THREE.MathUtils.degToRad(42), a1 = Math.PI * 2 - a0;
    s.absarc(0, 0, 1, a0, a1, false);
    s.absarc(0, 0, 0.55, a1, a0, true);
    s.closePath();
    const slot = new THREE.Path();
    slot.moveTo(SLOT.x - SLOT.w / 2, -SLOT.h / 2);
    slot.lineTo(SLOT.x + SLOT.w / 2, -SLOT.h / 2);
    slot.lineTo(SLOT.x + SLOT.w / 2, SLOT.h / 2);
    slot.lineTo(SLOT.x - SLOT.w / 2, SLOT.h / 2);
    slot.closePath();
    s.holes.push(slot);
    const g = new THREE.ExtrudeGeometry(s, { depth: 0.3, bevelEnabled: true, bevelThickness: 0.01, bevelSize: 0.008, bevelSegments: 2, curveSegments: 96 });
    g.translate(0, 0, -0.3);
    letter.add(new THREE.Mesh(g, blackMat));
  }
  letter.visible = false;
  scene.add(letter);

  const clamp01 = (x) => Math.max(0, Math.min(1, x));
  const seg = (x, a, b) => clamp01((x - a) / (b - a));
  const smoother = (t) => t * t * t * (t * (t * 6 - 15) + 10);
  const lerp = (a, b, t) => a + (b - a) * t;
  const V = (x, y, z = 0) => new THREE.Vector3(x - W / 2, H / 2 - y, z); // viewport px -> world
  const bez = (p0, p1, p2, p3, t) => {
    const u = 1 - t;
    return new THREE.Vector3()
      .addScaledVector(p0, u * u * u)
      .addScaledVector(p1, 3 * u * u * t)
      .addScaledVector(p2, 3 * u * t * t)
      .addScaledVector(p3, t * t * t);
  };
  const Q = (x, y, z) => new THREE.Quaternion().setFromEuler(new THREE.Euler(x, y, z));
  const D2R = Math.PI / 180;
  const flipQ = (a) => new THREE.Quaternion().setFromAxisAngle(new THREE.Vector3(1, 0, 0), a);
  const rect = (sel) => document.querySelector(sel).getBoundingClientRect();
  const put = (obj, pos, quat, scale) => {
    obj.visible = true;
    obj.position.copy(pos);
    obj.quaternion.copy(quat);
    obj.scale.setScalar(scale);
  };
  const hide = (...objs) => objs.forEach((o) => (o.visible = false));

  // Where each card floats before the agent uses it; r is its half-height in px.
  function scatter(i, yOffset = 0) {
    const depth = [1.02, 1.38, 1.73, 2.09, 2.45][i];
    const r = Math.min(W, H) * 0.08 * depth;
    const x = [0.14, 0.34, 0.55, 0.77, 0.99][i] * W;
    const y = H * ((STATIC ? 0.62 : 0.82) + i * 0.012) + yOffset;
    return { pos: V(x, y, depth * 40), quat: Q(-14 * D2R + i * 0.03, -14 * D2R + i * 0.05, (-9 + i * 4.5) * D2R), r };
  }

  function machineHero(h) {
    const cs = Math.min(W * 0.12, H * 0.2);
    const k = smoother(seg(h, 0, 0.3));
    const start = V(W * 0.86, H + M.h * cs * 1.6), mid = V(W * 0.64, H * 0.58);
    let pos = bez(start, start.clone().add(new THREE.Vector3(0, H * 0.35, 0)), mid.clone().add(new THREE.Vector3(W * 0.08, -H * 0.1, 0)), mid, k);
    const rock = h < 0.8 ? 1 : 1 - smoother(seg(h, 0.8, 1));
    const rx = (lerp(12, 18, rock) + 6 * Math.sin(h * 6.1) * rock) * D2R;
    const ry = (-22 + 30 * Math.sin(h * 3.7 + 0.4)) * D2R * rock;
    const rz = 5 * Math.sin(h * 4.3) * D2R * rock;
    let scale = cs;
    const dock = smoother(seg(h, 0.84, 1));
    if (dock > 0) {
      const b = rect("#heroBar");
      pos = pos.clone().lerp(V(b.left + b.width / 2, b.top + b.height / 2 + 10, 30), dock);
      scale = lerp(cs, Math.min(150 / M.w, cs), dock);
    }
    put(machine, pos, Q(rx, ry, rz), scale);
    restPaper();
    setPaper(PAPER.max * 0.6 * smoother(seg(h, 0.66, 0.84)));
    machine.updateMatrixWorld(true);
  }

  // A card standing in the feed slot: depth 0 sits on the slot, 1 is all the way in.
  const CARD_IN = 0.84; // card half-height, in machine units
  function slotPose(depth) {
    const y = M.top + 0.02 + CARD_IN * (1 - 2.05 * depth);
    return { pos: machine.localToWorld(new THREE.Vector3(0, y, M.feedZ)), quat: machine.quaternion.clone(), r: CARD_IN * machine.scale.x };
  }

  function cardsHero(h) {
    const topN = UP.clone().applyQuaternion(machine.quaternion);
    const topP = machine.localToWorld(new THREE.Vector3(0, M.top, 0));
    for (let i = 0; i < 5; i++) {
      cardClips[i].set(UP, 1e7);
      const sc = scatter(i);
      const end = [0.42, 0.47, 0.52, 0.57, 0.62][i];
      const fly = smoother(seg(h, end - 0.2, end));
      const sink = smoother(seg(h, end, end + 0.055));
      if (fly <= 0) {
        put(cards[i], sc.pos, sc.quat, sc.r);
        continue;
      }
      if (sink >= 1) {
        hide(cards[i]);
        continue;
      }
      if (fly >= 1) {
        cardClips[i].setFromNormalAndCoplanarPoint(topN, topP);
        const p = slotPose(sink);
        put(cards[i], p.pos, p.quat, p.r);
        continue;
      }
      const tg = slotPose(0);
      const up = new THREE.Vector3(0, 1, 0);
      const p = bez(sc.pos, sc.pos.clone().addScaledVector(up, H * 0.42).add(new THREE.Vector3(0, 0, 120)), tg.pos.clone().addScaledVector(up, H * 0.32).add(new THREE.Vector3(0, 0, 160)), tg.pos, fly);
      const q = sc.quat.clone().slerp(tg.quat, fly).multiply(flipQ(Math.PI * 2 * smoother(seg(fly, 0.1, 0.85))));
      put(cards[i], p, q, lerp(sc.r, tg.r, fly));
    }
  }

  function minisAbout() {
    const row = document.getElementById("sourceRow");
    const rr = row.getBoundingClientRect();
    const a = STATIC ? 1 : clamp01((H * 1.02 - rr.top) / (H * 0.5));
    const cells = row.querySelectorAll(".cell");
    const delay = [0.3, 0.15, 0, 0.15, 0.3];
    cells.forEach((cell, i) => {
      const c = cell.getBoundingClientRect();
      const t = smoother(seg(a, delay[i], delay[i] + 0.7));
      if (t <= 0 || c.bottom < -100 || c.top > H + 100) return hide(minis[i]);
      const r = Math.max(16, Math.min(38, c.width * 0.14));
      const end = V(c.right - r * 0.72 - 14, c.bottom - r - 14, 0);
      const start = V(W / 2, H + 80, 60);
      const p = bez(start, start.clone().add(new THREE.Vector3((i - 2) * 40, H * 0.5, 80)), end.clone().add(new THREE.Vector3(0, 160, 60)), end, t);
      const q = Q(lerp(2.4 + i, -12 * D2R, t), lerp(-1.6 * (i - 2), 12 * D2R, t), lerp(3 + i * 0.7, -6 * D2R, t));
      put(minis[i], p, q, lerp(64, r, t));
    });
  }

  function receiptScene(b, top) {
    const cs = Math.min(360, W * 0.25, H * 0.38) / M.w;
    const k = smoother(seg(b, 0, 0.18));
    const pos = V(W * 0.42, H * 1.7 + top, 0).lerp(V(W * 0.42, H * 0.68 + top, 0), k);
    const turn = smoother(seg(b, 0.1, 0.5));
    const sway = Math.sin(b * Math.PI * 3) * (1 - smoother(seg(b, 0.5, 0.7)));
    put(machine, pos, Q((14 + 4 * sway) * D2R, lerp(48, -14, turn) * D2R, 3 * sway * D2R), cs);
    setPaper(PAPER.max * smoother(seg(b, 0.2, 0.7)));
    const tear = smoother(seg(b, 0.74, 0.96));
    paperPivot.position.set(tear * 1.2, M.top + tear * 10, M.outZ + tear * 2);
    paperPivot.rotation.set(-tear * 0.6, tear * 0.9, tear * 0.7);
    if (tear >= 1) paper.visible = false;
    machine.updateMatrixWorld(true);
  }

  function specScene(s) {
    const lb = document.getElementById("letterBox").getBoundingClientRect();
    const R = Math.min(lb.width, lb.height) * 0.36;
    const center = V(lb.left + lb.width / 2, lb.top + lb.height / 2, 0);
    put(letter, center, new THREE.Quaternion(), R);
    const slot = center.clone().add(new THREE.Vector3(SLOT.x * R, 0, 0));
    const rIn = R * SLOT.h * 0.5 * 0.9;
    const r0 = rIn / 0.65;
    const starts = [0.01, 0.17, 0.33, 0.49, 0.65];
    const edge = Q(0, Math.PI / 2, 0);
    for (let i = 0; i < 5; i++) {
      const t = seg(s, starts[i], starts[i] + 0.35);
      if (t <= 0 || t >= 1) {
        hide(coins[i]);
        continue;
      }
      const approach = slot.clone().add(new THREE.Vector3(R * 0.1, 0, R * 0.9));
      const front = slot.clone().add(new THREE.Vector3(0, 0, R * 0.35));
      if (t < 0.55) {
        const u = smoother(t / 0.55);
        const p = bez(V(-W * 0.12, H * 1.15, 0), V(W * 0.2, H * 0.15, 200), V(W * 0.7, H * 0.25, 260), approach, u);
        const grow = u < 0.55 ? lerp(0.45, 1.5, smoother(u / 0.55)) : lerp(1.5, 0.65, smoother((u - 0.55) / 0.45));
        const q = Q(lerp(-0.5, 0, u), lerp(0.4 + Math.PI * 2, 0, u), lerp(1.2, 0, u) + i);
        put(coins[i], p, q, r0 * grow);
      } else if (t < 0.75) {
        const u = smoother((t - 0.55) / 0.2);
        put(coins[i], approach.lerp(front, u), Q(0, 0, i).slerp(edge, u), r0 * 0.65);
      } else {
        const u = smoother((t - 0.75) / 0.25);
        put(coins[i], front.lerp(slot.clone().add(new THREE.Vector3(0, 0, -R * 2.6)), u), edge, r0 * 0.65);
      }
    }
  }

  const progressOf = (sec) => {
    const r = sec.getBoundingClientRect();
    const span = r.height - H;
    return { p: span > 0 ? clamp01(-r.top / span) : 0, r };
  };
  const hero = document.getElementById("top");
  const receipt = document.getElementById("receipt");
  const spec = document.getElementById("spec");

  function layout() {
    W = innerWidth;
    H = innerHeight;
    renderer.setSize(W, H, false);
    camera.aspect = W / H;
    camera.position.set(0, 0, H / 2 / Math.tan((35 / 2) * D2R));
    camera.near = 10;
    camera.far = camera.position.z * 4;
    camera.updateProjectionMatrix();
  }

  function frame() {
    hide(machine, letter, ...cards, ...minis, ...coins);
    if (STATIC) {
      const top = hero.getBoundingClientRect().top;
      for (let i = 0; i < 5; i++) {
        const sc = scatter(i, top);
        if (sc.pos.y < H / 2 + sc.r && sc.pos.y > -H / 2 - sc.r) put(cards[i], sc.pos, sc.quat, sc.r);
      }
      minisAbout();
      return;
    }
    const hr = hero.getBoundingClientRect();
    const h = clamp01(-hr.top / (hr.height - H));
    const rc = progressOf(receipt);
    const sp = progressOf(spec);

    if (rc.r.top < H && rc.r.bottom > 0) receiptScene(rc.p, receipt.querySelector(".sticky").getBoundingClientRect().top);
    else {
      machineHero(h);
      cardsHero(h);
      // Once the bar has scrolled well past the top, the docked machine goes with it.
      if (rect("#heroBar").bottom < -200) hide(machine, ...cards);
    }
    if (sp.r.top < H && sp.r.bottom > 0) specScene(sp.p);
    minisAbout();
  }

  addEventListener("scroll", mark, { passive: true });
  addEventListener("resize", () => {
    layout();
    mark();
  });
  layout();
  const loop = () => {
    if (dirty) {
      dirty = false;
      frame();
      renderer.render(scene, camera);
    }
    requestAnimationFrame(loop);
  };
  loop();
  // Lenis keeps scrolling after the wheel stops; scroll events cover that, this covers late layout.
  setTimeout(mark, 500);
  document.fonts?.ready.then(mark);
}
