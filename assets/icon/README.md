# Aries icon

The project's mark is the Ariesworx ram (design decision 105), used for
packaging, the README, favicons and the documentation site. The two
SVGs are the source, copied byte for byte from the brand's transparent
marks: 1000×1000 artboards with the clear space built in (a quarter of
the mark's height on every side), a single path each, no external
reference. The PNGs and icons are exports of them.

The mark is Ariesworx LLC's brand mark and is not licensed under
AGPL-3.0-only with the code; a fork uses its own mark (design decision
106).

## Brand rules

| Mark | Hex | Use |
|---|---|---|
| Indigo | `#2E3192` | On light grounds |
| White | `#FFFFFF` | On dark grounds, Navy `#161628` among them |

Never indigo on Navy (under 2:1), never white on a light ground, and keep
the clear space the artboard has: scale the whole artboard, never crop
it to the mark. The one exception is the icons at 48 px and under, and
`favicon.svg`, which a browser draws at those sizes: with the clear
space the ram is about 10 px tall at 16 px and its horn blurs, so they
crop it (the maintainer's call). They are drawn from a square around
the path's bounds, `viewBox="56.1 56.1 887.7 887.7"`, which leaves 2/16
of the side as padding (2 px at 16 px).

## Files

| File | Use |
|---|---|
| `aries.svg` | Source, indigo (the brand's `ariesworx-ram-indigo.svg`) |
| `aries-dark.svg` | Source, white (the brand's `ariesworx-ram-white.svg`) |
| `aries-{16,32,48}.png` | Indigo, transparent, rendered from `aries.svg` cropped to the square around the mark |
| `aries-{64,128,256,512,1024}.png` | Indigo, transparent, rendered from `aries.svg`, the whole artboard |
| `favicon.svg` | Browser favicon: `aries.svg` cropped to the square around the mark, with a style that turns it white when the browser prefers a dark scheme |
| `favicon.ico` | Browser favicon: the 16, 32 and 48 px PNGs |
| `apple-touch-icon.png` | 180 px touch icon, indigo on opaque white (iOS fills transparency with black) |
| `aries.ico` | Windows multi-size icon: the 16, 32, 48 and 256 px PNGs |
| `social.png` / `social-dark.png` | GitHub / Open Graph social preview (1280×640): indigo on white, white on Navy, the mark only |

## How they were made

The PNGs were rendered from the SVGs by the Chromium that Playwright
drives, at a device scale of 1, the artboard scaled whole to each size
(to 640 px, centered, for the social previews), or for 48 px and under
the cropped square. The square's bounds are the path's `getBBox()` in
Chromium. The `.ico` files hold
those PNGs as they are, packed by a short program on Go's standard
library. Neither tool is in the repository: rerender with any SVG
renderer (Inkscape, `rsvg-convert`) when the source changes.

## GitHub social preview

In the repository settings → General → Social preview, upload
`social.png` (or `social-dark.png`).

## Site head

The documentation site (`internal/tools/docsite`) links these, with
paths relative to each page:

```html
<link rel="icon" href="/favicon.svg" type="image/svg+xml">
<link rel="icon" href="/favicon.ico" sizes="any">
<link rel="apple-touch-icon" href="/apple-touch-icon.png">
```

Packaging (`.ico` / `.icns` tooling) is planned in
[docs/design/packaging.md](../../docs/design/packaging.md) §2.
