# Social preview

`og.html` is the source for `site/img/og.png`, the 1200 × 630 image Discord, X and iMessage show
when the site is linked.

Render it with the repository root as the document root, so the site's fonts and artwork resolve:

```sh
python -m http.server 8124 --bind 127.0.0.1 --directory .
```

Open <http://127.0.0.1:8124/docs/social/og.html> and capture the viewport at exactly 1200 × 630.

The page draws the same harbor as the homepage (`site/harbor.js`), the same moon and dusk gradient
(`site/night.css`), and sets the type in the site's own Outfit and Inter files. To change the
wording or the sample track, edit `og.html`, re-capture, and commit the new `site/img/og.png`.

The README banner is `site/img/banner.png` at 1280 × 520. It is a rendered illustration, so changing
its wording needs a new render rather than an edit of this page.
