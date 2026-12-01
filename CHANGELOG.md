# Changelog

## 0.1.0

The first release of Seekgo, a small, private metasearch engine in one static Go binary, with no JavaScript, trackers or third-party requests on its pages.

- Web search through Bing, DuckDuckGo and Mojeek (and Startpage, if you turn it on), and image search through Bing and Brave, with the thumbnails loaded through Seekgo's own image proxy.
- Infoboxes for sums and unit conversions, and for Wikipedia once you set a contact.
- A JSON API shaped like SearXNG's, off until you switch it on, with an optional key.
- Preferences kept in one cookie, a rate limit for each visitor, and an `/engines` page that shows each engine's health.

Engines change their pages. When one does, that engine fails until Seekgo is updated, and `/engines` shows which.
