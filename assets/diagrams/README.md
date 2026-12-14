# Diagrams

The diagrams the documentation shows, and how to draw one. Each is
drawn in Figma and exported as SVG; the SVG here is what the pages show
on GitHub and on the documentation site, and the Figma file is its
editable source, which nothing needs to build.
`scripts/diagrams_test.go` holds every file here to [the SVG
rule](#the-svg-rule), and to the pages: each diagram is shown by a page
with alt text.

## Files

- One SVG per diagram, named `PAGE-SUBJECT.svg` in lowercase
  kebab-case, where PAGE is the stem of the page it serves (`readme`
  for the README) and SUBJECT what it shows:
  `concepts-issue-lifecycle.svg`. Nothing else is kept here but this
  README.
- The source is the Figma file **Aries diagrams**, held by the
  maintainer: one frame per diagram, named exactly as its SVG, without
  `.svg`. Ask the maintainer for access; its address is not written in
  the repository.
- A diagram describes how Aries behaves now (AGENTS.md, rule 17): a
  change to what it shows redraws it in the same pull request. It names
  nothing organization-specific (rule 1): `example.com`, `alice`, `bob`
  and invented ids such as `ar-0000abcd`. Its words are the glossary's
  ([docs/concepts.md](../../docs/concepts.md#glossary)).

## On a page

A page shows a diagram as an image with a relative path, which GitHub
shows and the site copies:

```markdown
![An issue is open until start claims it and makes it in_progress;
...](../assets/diagrams/concepts-issue-lifecycle.svg)
```

The alt text says what the diagram shows, in one to three sentences,
so that the page reads without it: in a terminal, to a screen reader,
or where images are off. It is not a caption ("Diagram of …"), and the
page's text does not lean on the picture alone. The diagram has no title
of its own: the heading above it is its title.

## Light and dark

Every diagram is a card with its own opaque background: a white
rectangle, the whole frame, with a 1 px border in `#D1D9E0` and corners
of radius 8, drawn in the one light palette below. One export serves
both themes; on a dark page it shows as a light card.

## Palette

The project's palette, with the contrast of the text drawn on each:

| Token | Hex | Use | Contrast |
|---|---|---|---|
| Ink | `#0E0E25` | Text, box strokes, arrows | 19:1 on white |
| Slate | `#535460` | Notes, secondary labels, dashed arrows | 7.5:1 on white, 6.7:1 on wash |
| Wash | `#F1F1F6` | Fill: the client side (people, agents, `aries`) | Ink on it, 17:1 |
| Cloud | `#F4F5F9` | Fill: storage (Postgres) | Ink on it, 17:1 |
| Lilac | `#979AF4` | Fill: a highlighted state | Ink on it, 7.4:1 |
| Indigo | `#2E3192` | A highlighted path: its arrows and label; accents | 10.7:1 on white |
| Paper | `#FFFFFF` | Background; fill: the server side (`sshd`, `ariesd`) | |
| Red | `#B42318` | A refusal, a revert | 6.6:1 on white |
| Green | `#1A7F37` | A pass, landed | 5.1:1 on white |
| Border | `#D1D9E0` | The card's border, a group's outline | |

Text is only ever Ink, Slate, Indigo, Red or Green, on Paper, Wash,
Cloud or Lilac: every such pair is at least 4.5:1. Lilac (2.6:1 on
white) is a fill only, never text or a thin line. Wash and Cloud are
barely apart from white (1.1:1), so a filled shape keeps its Ink stroke
wherever its edge matters. Color never carries a meaning alone: a red
arrow is also labeled "refused", a green one "passes".

## Type and sizes

- Text stays text, never outlined, so that it can be searched, read by
  a screen reader and kept small. Prose is in the Arial family:
  Helvetica where the reader has it (macOS), else Arial, else the
  system's sans-serif. Code is in a monospace face. Whatever font the
  Figma file draws with, the export sets each to a list that ends in a
  generic family, which the test requires:
  - labels and notes: `Helvetica, Arial, sans-serif`;
  - names from the code (`aries`, `ariesd stdio`, `closeWaits`), ops
    and flags: `Menlo, Consolas, monospace`.
- Labels 14 px, notes 12 px, in sentence case.
- The frame is 960 px wide (`viewBox="0 0 960 H"`) and at most 560 px
  tall, laid out on an 8 px grid.
- A box is at least 40 px tall, with corners of radius 6, a 1.5 px
  stroke and 16 px of padding; leave a fifth of its width spare, since
  the reader's font is not Arial's exact width.

## Boxes

| Shape | Means |
|---|---|
| Rounded box, stroked | A program or process: `aries`, `ariesd serve`, `sshd` |
| Rounded box in Wash, no stroke | An actor: a person, an agent |
| Cylinder | Postgres |
| Pill (fully rounded) | An issue's status: `open`, `in_progress`, `closed`; in Lilac, the one highlighted |
| Outline in Border, label at its top left | A group: the server, one machine |
| Dashed outline | Optional: there when turned on |

## Arrows

- A solid arrow, 1.5 px, with a filled 8 px head: a call, a request, a
  transition.
- A dashed arrow (4 px dashes, 4 px gaps): optional or asynchronous,
  such as an event pushed or a lease that lapses.
- Its label sits above it, in sentence case: the verb, or the op or
  command in monospace (`start`, `handoff --state done`).
- A two-headed arrow only for one connection that carries both ways.

## Export

1. In Figma, select the diagram's frame, then Export: format SVG, with
   *Include "id" attribute* off, *Outline text* off and *Simplify
   stroke* on.
2. In the exported file, set each `font-family` to its list above: the
   prose face's (such as `font-family="Inter"` or `"Arial"`) becomes
   `font-family="Helvetica, Arial, sans-serif"`, and the monospace
   face's (such as `"Roboto Mono"`) becomes `font-family="Menlo,
   Consolas, monospace"`. Change nothing else by hand.
3. Save it here as `PAGE-SUBJECT.svg`, show it on its page with alt
   text, and run `go test ./scripts/`.

## The SVG rule

Every SVG here:

- is at most 64 KiB;
- is well-formed XML whose root is an `<svg>` in the SVG namespace,
  with a `viewBox`;
- has no DOCTYPE or entity, and no processing instruction but the XML
  declaration;
- has only these elements, in the SVG namespace: `svg`, `g`, `defs`,
  `title`, `desc`, `rect`, `path`, `circle`, `ellipse`, `line`,
  `polyline`, `polygon`, `text`, `tspan`, `use`, `clipPath`, `mask`,
  `marker`, `linearGradient`, `radialGradient`, `stop`, and `filter`
  with its `fe*` primitives but `feImage`. So no `<script>`,
  `<style>`, `<foreignObject>`, `<image>`, `<a>`, or animation
  (`<set>`, `<animate>`), which could run code, fetch a file or change
  an attribute after the check;
- has attributes in no namespace, but for `xml:space`, `xlink:href` and
  namespace declarations;
- has no event handler: no attribute whose name begins with `on`;
- refers to nothing outside itself: `href` and `xlink:href` only to a
  `#fragment`; in every attribute, `url(` only before a `#fragment`
  (in any case, closed or not), and no `image-set()`, `src()`,
  `@import`, CSS escape or CSS comment; so no font, image, stylesheet
  or link is fetched;
- ends every `font-family` in a generic family (`sans-serif`,
  `monospace`, …), and never uses the `font` shorthand, which would
  name a family past that check;
- is shown by at least one page of the site (README.md, SECURITY.md,
  CHANGELOG.md or a page of docs/) with alt text, as `![alt](…)`, with
  or without a title, as a reference image (`![alt][ref]`), or as
  `<img src alt>`; and no page shows an image here that is not one of
  them.

A Figma export with the settings above keeps it with no change but the
fonts. It draws a dashed stroke as a filled outline under a `<mask>`
and clips with a `<clipPath>`, both referred to as `url(#id)` within
the file, which the rule allows.
