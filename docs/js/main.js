/* Sina Mohammadi — scroll-controlled 3D fly-through */
(() => {
  'use strict';

  const scenes = [...document.querySelectorAll('.scene')];
  const world = document.getElementById('world');
  const skyA = document.getElementById('skyA');
  const skyB = document.getElementById('skyB');
  const sun = document.getElementById('sun');
  const rail = document.getElementById('rail');
  const bar = document.getElementById('progressBar');
  const hint = document.getElementById('scrollHint');
  const canvas = document.getElementById('particles');
  const ctx = canvas.getContext('2d');

  const N = scenes.length;
  const DEPTH = 1000;               // px of z-distance between scenes
  const SCROLL_PER_SCENE = 1.35;    // viewport-heights of scroll per scene
  const reduced = matchMedia('(prefers-reduced-motion: reduce)').matches;

  /* nature palettes per scene: [gradient, sun x%, sun y%, sun opacity, particle color] */
  const moods = [
    ['linear-gradient(180deg,#1a2340 0%,#41556b 45%,#c98d5c 78%,#3c3a34 100%)', 76, 66, .95, '255,225,170'], // hero · dawn
    ['linear-gradient(180deg,#22384a 0%,#3d5e63 55%,#5d7c66 100%)',              70, 34, .55, '210,235,220'], // mission · misty morning
    ['linear-gradient(180deg,#274b40 0%,#3c6a52 55%,#6f9663 100%)',              22, 24, .45, '205,240,205'], // areas · forest green
    ['linear-gradient(180deg,#3d5330 0%,#7a8a44 55%,#c9a35c 100%)',              50, 26, .95, '255,232,170'], // education · golden field
    ['linear-gradient(180deg,#2c4636 0%,#4c6b45 55%,#8a8a4e 100%)',              30, 30, .6,  '235,240,190'], // pubs · leafy light
    ['linear-gradient(180deg,#23445c 0%,#3d6e83 55%,#79a9a2 100%)',              78, 26, .6,  '200,235,245'], // wind · sky blue
    ['linear-gradient(180deg,#4a2f3f 0%,#95504a 50%,#e08e55 100%)',              26, 60, 1,   '255,210,160'], // solar · sunset amber
    ['linear-gradient(180deg,#0f2b33 0%,#155048 55%,#2b7a63 100%)',              74, 22, .35, '150,235,200'], // ai · deep teal
    ['linear-gradient(180deg,#101a33 0%,#1d3350 55%,#2b5568 100%)',              28, 20, .3,  '170,205,255'], // twin · night blue
    ['linear-gradient(180deg,#1d3b40 0%,#2f6055 55%,#63925f 100%)',              66, 26, .5,  '205,240,210'], // skills · fresh green
    ['linear-gradient(180deg,#1c2a4a 0%,#4e5d7a 55%,#c78d63 100%)',              50, 62, .85, '255,222,180'], // phd · new dawn
    ['linear-gradient(180deg,#33263f 0%,#7c4b52 50%,#e69a5e 100%)',              50, 88, .9,  '255,215,170'], // contact · warm sunrise
  ];

  /* ---------- scroll sizing ---------- */
  const spacer = document.createElement('div');
  spacer.style.cssText = 'position:relative;pointer-events:none;visibility:hidden';
  document.body.appendChild(spacer);
  let vh = innerHeight, maxScroll = 1;
  function size() {
    vh = innerHeight;
    spacer.style.height = ((N - 1) * SCROLL_PER_SCENE * vh + vh) + 'px';
    maxScroll = (N - 1) * SCROLL_PER_SCENE * vh;
    canvas.width = innerWidth * devicePixelRatio;
    canvas.height = innerHeight * devicePixelRatio;
    ctx.setTransform(devicePixelRatio, 0, 0, devicePixelRatio, 0, 0);
  }
  size();
  addEventListener('resize', size);

  /* ---------- rail dots ---------- */
  scenes.forEach((s, i) => {
    const b = document.createElement('button');
    b.dataset.label = s.dataset.title;
    b.setAttribute('aria-label', s.dataset.title);
    b.addEventListener('click', () =>
      scrollTo({ top: i * SCROLL_PER_SCENE * vh, behavior: reduced ? 'auto' : 'smooth' }));
    rail.appendChild(b);
  });
  const dots = [...rail.children];

  /* ---------- reveal targets ---------- */
  const revealMap = scenes.map(s => [...s.querySelectorAll('[data-r]')]);

  /* ---------- sky mood crossfade ---------- */
  let moodIdx = -1, frontIsA = true;
  function setMood(i) {
    if (i === moodIdx) return;
    moodIdx = i;
    const [grad, sx, sy, so] = moods[i];
    const front = frontIsA ? skyA : skyB;
    const back = frontIsA ? skyB : skyA;
    back.style.background = grad;
    back.style.opacity = 1;
    front.style.opacity = 0;
    frontIsA = !frontIsA;
    sun.style.left = sx + '%';
    sun.style.top = sy + '%';
    sun.style.opacity = so;
    dots.forEach((d, k) => d.classList.toggle('active', k === i));
  }

  /* ---------- particles (drifting seeds / pollen) ---------- */
  const P = reduced ? 0 : 46;
  const parts = Array.from({ length: P }, () => ({
    x: Math.random(), y: Math.random(),
    r: .8 + Math.random() * 2.2,
    s: .12 + Math.random() * .3,          // rise speed
    ph: Math.random() * Math.PI * 2,      // sway phase
    a: .12 + Math.random() * .3,
  }));
  function drawParticles(t) {
    ctx.clearRect(0, 0, innerWidth, innerHeight);
    if (!P) return;
    const col = moods[Math.max(moodIdx, 0)][4];
    for (const p of parts) {
      p.y -= p.s / 900;
      if (p.y < -0.02) { p.y = 1.02; p.x = Math.random(); }
      const x = (p.x + Math.sin(t / 2600 + p.ph) * .015) * innerWidth;
      const y = p.y * innerHeight;
      ctx.beginPath();
      ctx.arc(x, y, p.r, 0, 7);
      ctx.fillStyle = `rgba(${col},${p.a})`;
      ctx.fill();
    }
  }

  /* ---------- camera ---------- */
  let target = scrollY, eased = scrollY;
  let mx = 0, my = 0, emx = 0, emy = 0;
  addEventListener('scroll', () => { target = scrollY; }, { passive: true });
  addEventListener('pointermove', e => {
    mx = e.clientX / innerWidth - .5;
    my = e.clientY / innerHeight - .5;
  }, { passive: true });

  addEventListener('keydown', e => {
    const cur = Math.round(eased / (SCROLL_PER_SCENE * vh));
    if (e.key === 'ArrowDown' || e.key === 'PageDown') {
      e.preventDefault();
      scrollTo({ top: Math.min(cur + 1, N - 1) * SCROLL_PER_SCENE * vh, behavior: 'smooth' });
    } else if (e.key === 'ArrowUp' || e.key === 'PageUp') {
      e.preventDefault();
      scrollTo({ top: Math.max(cur - 1, 0) * SCROLL_PER_SCENE * vh, behavior: 'smooth' });
    }
  });

  const clamp01 = v => v < 0 ? 0 : v > 1 ? 1 : v;
  const easeOut = v => 1 - Math.pow(1 - v, 3);

  function frame(t) {
    eased += (target - eased) * (reduced ? 1 : .075);
    if (Math.abs(target - eased) < .3) eased = target;

    emx += (mx - emx) * .06;
    emy += (my - emy) * .06;

    const p = clamp01(eased / maxScroll);
    bar.style.width = (p * 100) + '%';
    hint.classList.toggle('hidden', eased > vh * .4);

    const camZ = (eased / (SCROLL_PER_SCENE * vh)) * DEPTH;
    setMood(Math.max(0, Math.min(N - 1, Math.round(camZ / DEPTH))));

    world.style.transform =
      `rotateX(${(-emy * 3).toFixed(3)}deg) rotateY(${(emx * 3).toFixed(3)}deg)`;

    for (let i = 0; i < N; i++) {
      const s = scenes[i];
      const dz = i * DEPTH - camZ;              // >0 ahead, <0 behind
      if (dz > DEPTH * 3.2 || dz < -DEPTH * .7) {
        s.style.opacity = 0;
        s.style.visibility = 'hidden';
        s.classList.remove('live');
        continue;
      }
      s.style.visibility = 'visible';

      let o, blur = 0;
      if (dz >= 0) {                            // approaching
        o = easeOut(clamp01(1 - dz / (DEPTH * 2.1)));
        blur = clamp01(dz / (DEPTH * 2.1)) * 7;
      } else {                                  // passing through / behind
        o = clamp01(1 + dz / (DEPTH * .5));
      }
      s.style.opacity = o.toFixed(3);
      s.style.filter = blur > .25 ? `blur(${blur.toFixed(1)}px)` : 'none';
      s.style.transform =
        `translate(-50%,-50%) translateZ(${(-dz).toFixed(1)}px)`;
      s.classList.toggle('live', Math.abs(dz) < DEPTH * .5);

      /* staggered reveal of children as the scene arrives */
      const v = clamp01(1 - (dz - DEPTH * .12) / (DEPTH * .85));
      const els = revealMap[i];
      for (let k = 0; k < els.length; k++) {
        const vk = easeOut(clamp01((v - k * .07) / .62));
        els[k].style.opacity = vk.toFixed(3);
        els[k].style.transform = `translateY(${((1 - vk) * 34).toFixed(1)}px)`;
      }
    }

    drawParticles(t);
    requestAnimationFrame(frame);
  }
  requestAnimationFrame(frame);

  /* ---------- photo fade-in when real images load ---------- */
  document.querySelectorAll('.photo img').forEach(img => {
    if (img.complete && img.naturalWidth > 0) img.classList.add('loaded');
    else {
      img.addEventListener('load', () => img.classList.add('loaded'));
      img.addEventListener('error', () => img.remove()); // keep the artwork fallback
    }
  });
})();
