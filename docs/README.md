# Sina Mohammadi — Scroll-Controlled 3D Portfolio

A single-page, scroll-driven "fly-through" site: scrolling moves the camera **forward** through 12 scenes (hero → research areas → education → publications → projects → skills → PhD interests → contact), with nature-inspired color moods, drifting particles, spinning wind turbines and real nature photography.

## Run locally
No build step needed — it's a static site:

```bash
cd docs
python3 -m http.server 8000   # then open http://localhost:8000
```

or simply open `docs/index.html` in a browser (photos need internet access; offline, elegant SVG artwork is shown instead).

## Deploy on GitHub Pages
Repository → Settings → Pages → "Deploy from a branch" → select this branch and the `/docs` folder.

## Things to customize
- **LinkedIn / GitHub links** — in `index.html`, search for `TODO` in the contact section and replace the two `href="#"` values.
- **Photos** — each `<figure class="photo">` uses an Unsplash URL; swap `src` with your own photos (e.g. of your solar cooker prototype) any time.
- **Text** — all copy lives in `index.html`, one `<section class="scene">` per screen.
- **Scroll length** — `SCROLL_PER_SCENE` in `js/main.js` (viewport-heights of scroll per scene).
- **Color moods** — the `moods` array in `js/main.js` (background gradient, sun position/opacity, particle color per scene).
