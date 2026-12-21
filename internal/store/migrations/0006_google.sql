-- 0.11.0: what Google Search Console knows about a site, kept here so it
-- outlives the 16 months Google keeps it.

-- The numbers day by day. kind = 'type' (name = web, image, video, news,
-- discover, googleNews: the kinds of search), 'country' (name = the two
-- letters) or 'device' (Desktop, Phone, Tablet); the last two are web
-- search only. day is Google's day (Pacific time), YYYY-MM-DD.
CREATE TABLE gsc_days (
  site_id     INTEGER NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
  day         TEXT NOT NULL,
  kind        TEXT NOT NULL,
  name        TEXT NOT NULL,
  clicks      INTEGER NOT NULL DEFAULT 0,
  impressions INTEGER NOT NULL DEFAULT 0,
  position    REAL NOT NULL DEFAULT 0,   -- the average place that day
  PRIMARY KEY (site_id, kind, name, day)
) WITHOUT ROWID;

-- What Google makes of each page: in its index or not, and why.
CREATE TABLE gsc_pages (
  site_id          INTEGER NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
  url              TEXT NOT NULL,
  source           TEXT NOT NULL DEFAULT 'sitemap',  -- sitemap | asked (checked by hand)
  checked          INTEGER NOT NULL DEFAULT 0,       -- when Google was last asked (Unix), 0 = not yet
  verdict          TEXT NOT NULL DEFAULT '',         -- PASS = indexed
  coverage         TEXT NOT NULL DEFAULT '',         -- Google's words: "Submitted and indexed"…
  robots           TEXT NOT NULL DEFAULT '',
  indexing         TEXT NOT NULL DEFAULT '',
  fetch            TEXT NOT NULL DEFAULT '',
  crawled          INTEGER NOT NULL DEFAULT 0,       -- when Google last read the page
  crawled_as       TEXT NOT NULL DEFAULT '',
  google_canonical TEXT NOT NULL DEFAULT '',
  user_canonical   TEXT NOT NULL DEFAULT '',
  link             TEXT NOT NULL DEFAULT '',         -- the page's report in Search Console
  rich             TEXT NOT NULL DEFAULT '',         -- JSON: rich results found (Breadcrumbs…)
  error            TEXT NOT NULL DEFAULT '',         -- why the last check failed
  PRIMARY KEY (site_id, url)
) WITHOUT ROWID;
CREATE INDEX gsc_pages_due ON gsc_pages(site_id, checked);
