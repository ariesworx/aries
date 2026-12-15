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
  `concepts-issue-lifecycle.svg`. A diagram may have a dark twin,
  `PAGE-SUBJECT-dark.svg`, the same drawing in the dark palette
  ([Light and dark](#light-and-dark)). Nothing else is kept here but
  this README.
- The source is the Figma file **Aries diagrams**, held by the
  maintainer: one frame per diagram, named exactly as its SVG, without
  `.svg`, and a dark twin's frame, `PAGE-SUBJECT-dark`, beside it. Ask
  the maintainer for access; its address is not written in the
  repository.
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

A diagram with a dark twin is shown as a `<picture>`, as README.md
shows the logo: the dark twin in a `<source>` for the dark theme, and
the light one in its `<img>` with the alt text. It is an HTML block of
its own, with a blank line before and after, which GitHub and the
documentation site both pass through; the site copies both files.

```html
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../assets/diagrams/concepts-issue-lifecycle-dark.svg">
  <img src="../assets/diagrams/concepts-issue-lifecycle.svg" alt="An issue is open until start claims it and makes it in_progress; ...">
</picture>
```

The alt text says what the diagram shows, in one to three sentences,
so that the page reads without it: in a terminal, to a screen reader,
or where images are off. It is not a caption ("Diagram of …"), and the
page's text does not lean on the picture alone. The diagram has no title
of its own: the heading above it is its title.

## Light and dark

Every diagram is a card with its own opaque background: a rectangle,
the whole frame, with a 1 px border and corners of radius 8, drawn in
the light palette below: white, with a `#D1D9E0` border. On a dark page
it shows as a light card.

A diagram may also have a dark twin, `NAME-dark.svg`: the same frame
drawn again in the dark palette, token for token, so that the card is
`#161628`, the documentation site's dark background, with a `#535460`
border. A page shows the pair through a `<picture>`
([On a page](#on-a-page)), and the reader's theme picks one. A diagram
without a twin is shown as before, on a light card in both themes.

## Palette

The project's palette in each theme, with the contrast of the text
drawn on each fill. The dark values are the documentation site's dark
theme (`internal/tools/docsite/page.go`) and the brand's colors.

| Token | Light | Dark | Use |
|---|---|---|---|
| Ink | `#0E0E25` | `#F4F5F9` | Text, box strokes, arrows |
| Slate | `#535460` | `#A9AAC0` | Notes, secondary labels, dashed arrows |
| Wash | `#F1F1F6` | `#0E0E25` | Fill: the client side (people, agents, `aries`) |
| Cloud | `#F4F5F9` | `#0E0E25` | Fill: storage (Postgres) |
| Lilac | `#979AF4` | `#2E3192` | Fill: a highlighted state |
| Indigo | `#2E3192` | `#979AF4` | A highlighted path: its arrows and label; accents |
| Paper | `#FFFFFF` | `#161628` | Background; fill: the server side (`sshd`, `ariesd`) |
| Red | `#B42318` | `#F97066` | A refusal, a revert |
| Green | `#1A7F37` | `#3FB950` | A pass, landed |
| Border | `#D1D9E0` | `#535460` | The card's border, a group's outline |

Contrast of each text color on Paper, Wash, Cloud and Lilac:

| Text | Light: Paper, Wash, Cloud | Light: Lilac | Dark: Paper, Wash and Cloud | Dark: Lilac |
|---|---|---|---|---|
| Ink | 18.9, 16.8, 17.4 | 7.4 | 16.3, 17.4 | 9.8 |
| Slate | 7.5, 6.7, 6.9 | 2.9 | 7.8, 8.3 | 4.7 |
| Indigo | 10.7, 9.5, 9.8 | 4.2 | 7.0, 7.4 | 4.2 |
| Red | 6.6, 5.8, 6.0 | 2.6 | 6.4, 6.8 | 3.8 |
| Green | 5.1, 4.5, 4.7 | 2.0 | 7.0, 7.5 | 4.2 |

(Ratios to 1; light Green on Wash is 4.51.)

Text is only ever Ink, Slate, Indigo, Red or Green, on Paper, Wash or
Cloud, and on Lilac it is Ink only, in both themes: every such pair is
at least 4.5:1. Lilac is a fill only, never text or a thin line. Wash
and Cloud are barely apart from Paper (1.1:1 in both themes), so a
filled shape keeps its Ink stroke wherever its edge matters. Color
never carries a meaning alone: a red arrow is also labeled "refused", a
green one "passes".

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
4. For a dark twin, duplicate the frame as `PAGE-SUBJECT-dark`, swap
   each color for its dark value in the palette, export it the same
   way as `PAGE-SUBJECT-dark.svg`, and change the page's image to the
   `<picture>` above. Check both on a light and a dark page.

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
  `<img src alt>`, in a `<picture>` or not; and no page shows an image
  here that is not one of them;
- if it is a dark twin, `NAME-dark.svg`, has its light twin `NAME.svg`
  here, and is shown only as the `<source media="(prefers-color-scheme:
  dark)">` of a `<picture>` whose `<img>` is `NAME.svg` with alt text.
  A diagram need not have a dark twin.

A Figma export with the settings above keeps it with no change but the
fonts. It draws a dashed stroke as a filled outline under a `<mask>`
and clips with a `<clipPath>`, both referred to as `url(#id)` within
the file, which the rule allows.
