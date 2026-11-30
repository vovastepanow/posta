# SEO: posta.rocks

The public home page and three feature pages contain Russian HTML content, unique titles/descriptions, canonical HTTPS URLs and internal links. No robot-specific HTML is served. Guest state is not a crawlable URL. The sitemap contains only public canonical URLs; robots.txt excludes service endpoints and private paths. API responses carry noindex/nofollow. Never use robots.txt as a security boundary.

After deployment check HTTP 200 on /, /robots.txt, /sitemap.xml and feature pages, HTTP 404 on nonexistent URLs, TLS and redirect from HTTP and www to https://posta.rocks. Check that the reverse proxy routes these paths to the Go service, not an old landing document root. Add the domain in Google Search Console and Yandex Webmaster, verify ownership via DNS, submit https://posta.rocks/sitemap.xml and request indexing. Measure actual LCP/INP/CLS and mobile usability; no ranking guarantee. Do not invent reviews, pricing, supported networks or mass-generate query pages.
